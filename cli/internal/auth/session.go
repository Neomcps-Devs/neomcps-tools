package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/store"
)

// refreshMargin is how long an access token must still work to be used: a shorter-lived one is refreshed first, so
// a request never leaves with a token about to expire, and `neomcps auth token` prints one that works for at least
// this long.
const refreshMargin = 60 * time.Second

// Session is the Provider of a profile `neomcps login` saved. Token returns the stored access token while it works
// for more than a minute and refreshes it otherwise; Refresh renews a token neo refused. Every renewal runs under the
// configuration directory's lock and reads the stored tokens again first, so concurrent neomcps processes rotate a
// refresh token once (spec/credentials.md, "Refresh has one owner"). A refresh neo answers invalid_grant deletes the
// tokens and keeps the profile.
type Session struct {
	profile store.Profile
	host    *url.URL
	dir     store.Dir
	tokens  store.TokenStore
	oauth   *OAuthClient

	mu      sync.Mutex
	current store.Tokens
}

// NewSession is the Provider of profile p, whose grant host issued and whose tokens are in tokens.
func NewSession(p store.Profile, host *url.URL, dir store.Dir, tokens store.TokenStore, oauth *OAuthClient) *Session {
	return &Session{profile: p, host: host, dir: dir, tokens: tokens, oauth: oauth}
}

// Token returns an access token that works for at least a minute.
func (s *Session) Token(ctx context.Context) (Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.current.ValidFor(s.oauth.now(), refreshMargin) {
		if err := s.renew(ctx, ""); err != nil {
			return Token{}, err
		}
	}
	return s.bearer(), nil
}

// Refresh replaces the access token neo refused.
func (s *Session) Refresh(ctx context.Context, rejected Token) (Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.renew(ctx, rejected.Value); err != nil {
		return Token{}, err
	}
	return s.bearer(), nil
}

// renew makes s.current a working pair: the stored one when it works and is not the access token neo rejected,
// otherwise a refreshed one, stored before the lock is released. When it fails, s.current is empty.
func (s *Session) renew(ctx context.Context, rejected string) error {
	s.current = store.Tokens{}
	unlock, err := s.dir.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	item := s.profile.Item()
	t, err := s.tokens.Get(item)
	if errors.Is(err, store.ErrNotFound) {
		return s.ended()
	}
	if err != nil {
		return err
	}
	if t.AccessToken != rejected && t.ValidFor(s.oauth.now(), refreshMargin) {
		s.current = t
		return nil
	}
	m, err := s.oauth.Discover(ctx, s.host)
	if err != nil {
		return fmt.Errorf("renewing the sign-in %s: %w", s.profile.Name, err)
	}
	r, err := s.oauth.Refresh(ctx, m, s.profile.ClientID, t.RefreshToken)
	var oe *OAuthError
	if errors.As(err, &oe) && oe.Code == "invalid_grant" {
		if err := s.tokens.Delete(item); err != nil {
			return err
		}
		return s.ended()
	}
	if err != nil {
		return fmt.Errorf("renewing the sign-in %s: %w", s.profile.Name, err)
	}
	if err := s.tokens.Set(item, r.Tokens); err != nil {
		return fmt.Errorf("neo renewed the sign-in %s, but it could not be saved and ends at its next renewal: %w",
			s.profile.Name, err)
	}
	s.current = r.Tokens
	return nil
}

func (s *Session) bearer() Token {
	return Token{Scheme: "Bearer", Value: s.current.AccessToken, Expiry: s.current.ExpiresAt,
		Source: "profile " + s.profile.Name}
}

func (s *Session) ended() error {
	return &SignInEndedError{Profile: s.profile.Name, Login: LoginCommand(s.profile.OrgSlug, s.host)}
}
