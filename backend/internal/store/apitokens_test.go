package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestAPIToken_lifecycle(t *testing.T) {
	s, ctx := open(t), t.Context()
	expires := now.Add(30 * 24 * time.Hour)
	add := func(tok APIToken) APIToken {
		t.Helper()
		got, err := s.AddAPIToken(ctx, tok)
		if err != nil {
			t.Fatalf("AddAPIToken: %v", err)
		}
		tok.ID = got.ID
		if !reflect.DeepEqual(got, tok) {
			t.Errorf("AddAPIToken = %+v, want %+v", got, tok)
		}
		return got
	}
	first := add(APIToken{Name: "mac", TokenHash: []byte("h1"), Prefix: "api_abcd", CreatedAt: now, ExpiresAt: &expires})
	second := add(APIToken{Name: "mac", TokenHash: []byte("h2"), Prefix: "api_efgh", CreatedAt: now})
	if _, err := s.AddAPIToken(ctx, APIToken{Name: "x", TokenHash: []byte("h1"), CreatedAt: now}); err == nil {
		t.Error("two tokens with one hash")
	}
	if got, err := s.APITokens(ctx); err != nil || !reflect.DeepEqual(got, []APIToken{second, first}) {
		t.Errorf("APITokens = %+v, %v, want the newest first", got, err)
	}
	if got, ok, err := s.APITokenByHash(ctx, []byte("h1")); err != nil || !ok || !reflect.DeepEqual(got, first) {
		t.Errorf("APITokenByHash = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := s.APITokenByHash(ctx, []byte("nope")); ok || err != nil {
		t.Errorf("an unknown hash = %v, %v", ok, err)
	}
	if err := s.DeleteAPIToken(ctx, second.ID); err != nil {
		t.Fatalf("DeleteAPIToken: %v", err)
	}
	if err := s.DeleteAPIToken(ctx, second.ID); !errors.Is(err, ErrNoAPIToken) {
		t.Errorf("second DeleteAPIToken = %v, want ErrNoAPIToken", err)
	}
	// A page still showing the deleted token must not revoke this one in its place.
	if third := add(APIToken{Name: "new", TokenHash: []byte("h3"), CreatedAt: now}); third.ID == second.ID {
		t.Error("a deleted token's id is used again")
	}
}

func TestTouchAPIToken(t *testing.T) {
	s, ctx := open(t), t.Context()
	if _, err := s.AddAPIToken(ctx, APIToken{Name: "mac", TokenHash: []byte("h1"), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ after, want time.Duration }{
		{0, 0}, {59 * time.Second, 0}, {time.Minute, time.Minute},
	} {
		tok, _, err := s.APITokenByHash(ctx, []byte("h1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.TouchAPIToken(ctx, tok, now.Add(step.after)); err != nil {
			t.Fatal(err)
		}
		tok, _, err = s.APITokenByHash(ctx, []byte("h1"))
		if err != nil || tok.LastUsedAt == nil || !tok.LastUsedAt.Equal(now.Add(step.want)) {
			t.Errorf("used after %s: last use = %v, %v, want after %s", step.after, tok.LastUsedAt, err, step.want)
		}
	}
}
