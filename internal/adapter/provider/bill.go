package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// InvalidBill returns an ErrInvalidBill that says why.
func InvalidBill(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidBill}, args...)...)
}

// BillFen parses an amount of a bill, in yuan, into fen. It may be negative.
// Bills print some amounts, such as WeChat Pay's fees, with more than two
// decimals; those beyond fen must be zeros.
func BillFen(yuan string) (int64, error) {
	s, negative := strings.CutPrefix(yuan, "-")
	whole, part, dot := strings.Cut(s, ".")
	if dot && len(part) > 2 {
		if strings.Trim(part[2:], "0") != "" {
			return 0, fmt.Errorf("amount %q has a part of a fen", yuan)
		}
		s = whole + "." + part[:2]
	}
	fen, err := Fen(s)
	if err != nil {
		return 0, fmt.Errorf("amount %q is not yuan", yuan)
	}
	if negative {
		fen = -fen
	}
	return fen, nil
}

// Sum adds the amounts of a bill and compares them with the totals the bill
// prints.
type Sum struct{ total int64 }

// Add adds n. A sum out of range fails.
func (s *Sum) Add(n int64) error {
	if n > 0 && s.total > math.MaxInt64-n || n < 0 && s.total < math.MinInt64-n {
		return InvalidBill("a total is out of range")
	}
	s.total += n
	return nil
}

// Equals compares the sum with a printed total, in yuan.
func (s *Sum) Equals(name, printed string) error {
	want, err := BillFen(printed)
	if err != nil {
		return InvalidBill("%s: %v", name, err)
	}
	if want != s.total {
		return InvalidBill("%s is %d fen, the rows add up to %d", name, want, s.total)
	}
	return nil
}

// Count compares a printed number of rows with the number read.
func Count(name, printed string, got int) error {
	if n, err := strconv.Atoi(printed); err != nil || n != got {
		return InvalidBill("%s is %q, %d rows were read", name, printed, got)
	}
	return nil
}

// Columns finds the named columns in a bill's header, each of which must be
// there once, and returns their indexes.
func Columns(header []string, names ...string) (map[string]int, error) {
	at := make(map[string]int, len(names))
	for i, h := range header {
		if _, twice := at[h]; twice {
			return nil, InvalidBill("column %q is there twice", h)
		}
		at[h] = i
	}
	for _, n := range names {
		if _, ok := at[n]; !ok {
			return nil, InvalidBill("no column %q", n)
		}
	}
	return at, nil
}

// Download reads the body of a bill's file, of at most limit bytes. The URL
// of the file is a secret for as long as it is valid, so errors do not say
// it.
func Download(ctx context.Context, client *http.Client, req *http.Request, limit int64) ([]byte, error) {
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("download the bill from %s: %w", req.URL.Host, errors.Unwrap(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download the bill from %s: status %d", req.URL.Host, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download the bill from %s: %w", req.URL.Host, err)
	}
	if int64(len(data)) > limit {
		return nil, InvalidBill("the file is larger than %d bytes", limit)
	}
	return data, nil
}
