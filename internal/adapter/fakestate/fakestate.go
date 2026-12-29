// Package fakestate keeps what the fakes of the payment providers hold in
// memory in a file, so that a fake that runs for long, such as
// an offline test fixture, still knows its payments after a restart, and till can
// refund them. It is for the fakes alone: nothing of till's reads it.
package fakestate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Marshal encodes v as JSON by the names of its fields, those that are not
// exported too: the fakes' types carry the providers' JSON tags, which leave
// out what a provider does not show. Two pointers to one value become two
// values: whoever reads them back joins them.
func Marshal(v any) ([]byte, error) {
	rv := reflect.ValueOf(v)
	// Fields that are not exported are read through their address.
	at := reflect.New(rv.Type()).Elem()
	at.Set(rv)
	tree, err := encode(at)
	if err != nil {
		return nil, err
	}
	return json.Marshal(tree)
}

// Unmarshal decodes what Marshal made into the value that v points to. A
// field that data does not name keeps its value, and one that v does not
// have is an error. The maps of a struct that v points to are never nil
// after it: a fake writes to them, whatever its file left out.
func Unmarshal(data []byte, v any) error {
	rv := reflect.ValueOf(v).Elem()
	if err := decode(data, rv); err != nil || rv.Kind() != reflect.Struct {
		return err
	}
	for _, field := range rv.Fields() {
		if f := open(field); f.Kind() == reflect.Map && f.IsNil() {
			f.Set(reflect.MakeMap(f.Type()))
		}
	}
	return nil
}

var timeType = reflect.TypeFor[time.Time]()

// open returns a field that can be read and set, exported or not.
func open(f reflect.Value) reflect.Value {
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
}

func encode(v reflect.Value) (any, error) {
	if v.Type() == timeType {
		return v.Interface(), nil
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil, nil
		}
		return encode(v.Elem())
	case reflect.Struct:
		out := map[string]any{}
		for i := range v.NumField() {
			f, err := encode(open(v.Field(i)))
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", v.Type(), v.Type().Field(i).Name, err)
			}
			out[v.Type().Field(i).Name] = f
		}
		return out, nil
	case reflect.Map:
		if v.IsNil() || v.Type().Elem().Kind() == reflect.Interface {
			return v.Interface(), nil
		}
		out := map[string]any{}
		for key, value := range v.Seq2() {
			at := reflect.New(value.Type()).Elem()
			at.Set(value)
			e, err := encode(at)
			if err != nil {
				return nil, err
			}
			out[key.String()] = e
		}
		return out, nil
	case reflect.Slice:
		if v.IsNil() || v.Type().Elem().Kind() == reflect.Uint8 {
			return v.Interface(), nil
		}
		out := make([]any, v.Len())
		for i := range v.Len() {
			var err error
			if out[i], err = encode(v.Index(i)); err != nil {
				return nil, err
			}
		}
		return out, nil
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return nil, fmt.Errorf("cannot keep a %s", v.Type())
	}
	return v.Interface(), nil
}

func decode(data []byte, v reflect.Value) error {
	if v.Type() == timeType {
		return json.Unmarshal(data, v.Addr().Interface())
	}
	null := bytes.Equal(data, []byte("null"))
	switch v.Kind() {
	case reflect.Pointer:
		if null {
			v.SetZero()
			return nil
		}
		v.Set(reflect.New(v.Type().Elem()))
		return decode(data, v.Elem())
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return fmt.Errorf("%s: %w", v.Type(), err)
		}
		for name, raw := range fields {
			sf, ok := v.Type().FieldByName(name)
			if !ok || len(sf.Index) != 1 {
				return fmt.Errorf("%s has no field %s", v.Type(), name)
			}
			if err := decode(raw, open(v.FieldByIndex(sf.Index))); err != nil {
				return fmt.Errorf("%s.%s: %w", v.Type(), name, err)
			}
		}
		return nil
	case reflect.Map:
		if null || v.Type().Elem().Kind() == reflect.Interface {
			return json.Unmarshal(data, v.Addr().Interface())
		}
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(data, &entries); err != nil {
			return err
		}
		v.Set(reflect.MakeMapWithSize(v.Type(), len(entries)))
		for key, raw := range entries {
			e := reflect.New(v.Type().Elem()).Elem()
			if err := decode(raw, e); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(key).Convert(v.Type().Key()), e)
		}
		return nil
	case reflect.Slice:
		if null || v.Type().Elem().Kind() == reflect.Uint8 {
			return json.Unmarshal(data, v.Addr().Interface())
		}
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return err
		}
		v.Set(reflect.MakeSlice(v.Type(), len(items), len(items)))
		for i, raw := range items {
			if err := decode(raw, v.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	return json.Unmarshal(data, v.Addr().Interface())
}

// Number returns the number of what a fake makes next, after last: the time in
// milliseconds, or last plus one when that is later. A fake whose file was
// lost, or is older than till's database, thus gives no number twice, which
// till would take for a notification or a trade that it knows.
func Number(last int) int { return max(last+1, int(time.Now().UnixMilli())) }

// Keeper is a fake whose state can be kept.
type Keeper interface {
	// Save returns the state, and Restore takes back what Save returned.
	Save() ([]byte, error)
	Restore([]byte) error
}

// File keeps the state of fakes in a file. A nil File keeps nothing.
type File struct {
	path  string
	fakes map[string]Keeper

	mu   sync.Mutex
	last []byte
}

// Open reads the state of fakes, by name, from the file at path, which need
// not be there yet. With an empty path it returns nil: the fakes keep their
// state in memory alone.
func Open(path string, fakes map[string]Keeper) (*File, error) {
	if path == "" {
		return nil, nil
	}
	f := &File{path: path, fakes: fakes}
	if err := f.sweep(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// As good as found out now that the file cannot be written.
		return f, f.Write()
	case err != nil:
		return nil, err
	}
	var states map[string]json.RawMessage
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for name, k := range fakes {
		if state, ok := states[name]; ok {
			if err := k.Restore(state); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, name, err)
			}
		}
	}
	f.last = data
	return f, nil
}

// sweep removes what writes that were killed left next to the file.
func (f *File) sweep() error {
	entries, err := os.ReadDir(filepath.Dir(f.path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		n, ok := strings.CutPrefix(e.Name(), filepath.Base(f.path)+".")
		if ok && n != "" && strings.Trim(n, "0123456789") == "" && e.Type().IsRegular() {
			err = errors.Join(err, os.Remove(filepath.Join(filepath.Dir(f.path), e.Name())))
		}
	}
	return err
}

// Write writes the state when it changed since the last time. The file is
// replaced whole, so that a crash leaves the old one or the new one.
func (f *File) Write() error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	states := map[string]json.RawMessage{}
	for name, k := range f.fakes {
		state, err := k.Save()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		states[name] = state
	}
	data, err := json.Marshal(states)
	if err != nil || bytes.Equal(data, f.last) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), filepath.Base(f.path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return err
	}
	f.last = data
	return nil
}

// Handler serves next and writes the state before each answer goes out, so
// that nobody is told of a payment that a crash would forget. When it cannot
// be written, the answer is a 500 and failed is told why.
func (f *File) Handler(next http.Handler, failed func(error)) http.Handler {
	if f == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		if err := f.Write(); err != nil {
			failed(err)
			http.Error(w, "the fake cannot write its state", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		maps.Copy(h, rec.Header())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}
