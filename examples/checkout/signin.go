package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luminyra/seal"
	ward "github.com/luminyra/ward/sdk/go"
)

// The cookies: the access token of who signed in, which the shop checks at
// every request and keeps nowhere else, and what it remembers across the trip
// to ward. No script can read either.
const (
	tokenCookie = "till_demo"
	loginCookie = "till_demo_login"
)

func (s *shop) cookie(name, value string, age time.Duration) *http.Cookie {
	u, _ := url.Parse(s.url)
	seconds := int(age / time.Second)
	if value == "" {
		seconds = -1
	}
	return &http.Cookie{Name: name, Value: value, Path: u.Path + "/", MaxAge: seconds, HttpOnly: true, Secure: u.Scheme == "https", SameSite: http.SameSiteLaxMode}
}

type personKey struct{}

// person is who signed in.
func person(r *http.Request) ward.Identity {
	id, _ := r.Context().Value(personKey{}).(ward.Identity)
	return id
}

// operators serves next to people who signed in at ward and have the role,
// and to nobody else.
func (s *shop) operators(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id ward.Identity
		err := errors.New("no token")
		if c, cerr := r.Cookie(tokenCookie); cerr == nil {
			id, err = s.verifier.Verify(r.Context(), c.Value)
		}
		switch {
		case errors.Is(err, seal.ErrKeysUnavailable):
			s.failed(w, r, http.StatusServiceUnavailable, "ward cannot be reached. Try again.", err)
		case err != nil && r.Method == http.MethodGet:
			http.Redirect(w, r, s.url+"/login?back="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		case err != nil:
			s.render(w, r, http.StatusUnauthorized, "message", view{Title: "Sign in again", Text: "Your sign-in has lapsed, and nothing was done.", Link: s.url + "/login", Label: "Sign in"})
		case id.IsMachine() || !id.HasRole(s.role):
			s.render(w, r, http.StatusForbidden, "message", view{Title: "You have no access", Text: "This page is for the administrators of till's console alone.",
				Link: s.url + "/login?again=1", Label: "Sign in with another account"})
		default:
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), personKey{}, id)))
		}
	})
}

// pending is a sign-in under way.
type pending struct{ State, Verifier, Back string }

// login sends the browser to ward.
func (s *shop) login(w http.ResponseWriter, r *http.Request) {
	p := pending{State: rand.Text(), Verifier: rand.Text() + rand.Text(), Back: r.FormValue("back")}
	// Back only to a page of the shop's own.
	if !strings.HasPrefix(p.Back, "/") || strings.HasPrefix(p.Back, "//") || strings.ContainsAny(p.Back, "\\\r\n") {
		p.Back = "/"
	}
	data, _ := json.Marshal(p)
	http.SetCookie(w, s.cookie(loginCookie, base64.RawURLEncoding.EncodeToString(data), 10*time.Minute))
	sum := sha256.Sum256([]byte(p.Verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {s.clientID}, "redirect_uri": {s.url + "/callback"}, "scope": {"openid"},
		"state": {p.State}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if r.FormValue("again") != "" {
		q.Set("prompt", "login")
	}
	http.Redirect(w, r, s.issuer+"/oauth2/authorize?"+q.Encode(), http.StatusSeeOther)
}

// callback takes the browser back from ward, with a code to trade for a token.
func (s *shop) callback(w http.ResponseWriter, r *http.Request) {
	var p pending
	if c, err := r.Cookie(loginCookie); err == nil {
		data, _ := base64.RawURLEncoding.DecodeString(c.Value)
		_ = json.Unmarshal(data, &p)
	}
	http.SetCookie(w, s.cookie(loginCookie, "", 0))
	if p.State == "" || subtle.ConstantTimeCompare([]byte(p.State), []byte(r.FormValue("state"))) != 1 {
		s.render(w, r, http.StatusBadRequest, "message", view{Title: "Sign in again", Text: "This sign-in was not started here, or took too long.", Link: s.url + "/login", Label: "Sign in"})
		return
	}
	if e := r.FormValue("error"); e != "" {
		s.failed(w, r, http.StatusBadGateway, "ward did not sign you in.", errors.New(e))
		return
	}
	token, age, err := s.trade(r.Context(), r.FormValue("code"), p.Verifier)
	if err != nil {
		s.failed(w, r, http.StatusBadGateway, "ward did not sign you in.", err)
		return
	}
	http.SetCookie(w, s.cookie(tokenCookie, token, age))
	http.Redirect(w, r, s.url+p.Back, http.StatusSeeOther)
}

// trade trades a code for an access token.
func (s *shop) trade(ctx context.Context, code, verifier string) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.url + "/callback"}, "client_id": {s.clientID}, "code_verifier": {verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.ward+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		return "", 0, fmt.Errorf("the token endpoint answered %d %s", resp.StatusCode, out.Error)
	}
	return out.AccessToken, time.Duration(max(out.ExpiresIn, 1)) * time.Second, nil
}

// logout forgets the token. The browser stays signed on at ward.
func (s *shop) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.cookie(tokenCookie, "", 0))
	s.render(w, r, http.StatusOK, "message", view{Title: "Signed out", Link: s.url + "/login", Label: "Sign in"})
}

// failed says what went wrong, and logs why.
func (s *shop) failed(w http.ResponseWriter, r *http.Request, status int, text string, err error) {
	s.log.WarnContext(r.Context(), "request failed", slog.String("path", r.URL.Path), slog.Int("status", status), slog.Any("error", err))
	s.render(w, r, status, "message", view{Title: "That did not work", Text: text, Link: s.url + "/", Label: "Back to the shop"})
}
