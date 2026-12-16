package ui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OIDC signs users in through an OpenID Connect provider, with the
// authorization code flow and PKCE. Claims are read from the provider's
// userinfo endpoint over TLS.
//
// A user's role comes from the RoleClaim claim (groups by default): being
// in AdminGroup gives admin, in OperatorGroup operator, otherwise
// DefaultRole. With DefaultRole empty, users in neither group are refused.
type OIDC struct {
	Issuer        string
	ClientID      string
	ClientSecret  string
	RedirectURL   string
	RoleClaim     string
	AdminGroup    string
	OperatorGroup string
	DefaultRole   Role
	Client        *http.Client

	mu      sync.Mutex
	doc     *oidcDocument
	pending map[string]oidcPending
}

type oidcDocument struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

type oidcPending struct {
	verifier string
	redirect string
	expires  time.Time
}

func (o *OIDC) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (o *OIDC) document(ctx context.Context) (*oidcDocument, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.doc != nil {
		return o.doc, nil
	}
	var doc oidcDocument
	if err := o.getJSON(ctx, strings.TrimRight(o.Issuer, "/")+"/.well-known/openid-configuration", "", &doc); err != nil {
		return nil, err
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.UserinfoEndpoint == "" {
		return nil, errors.New("the provider's configuration lacks an endpoint")
	}
	o.doc = &doc
	return o.doc, nil
}

func (o *OIDC) getJSON(ctx context.Context, target, bearer string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return o.do(req, into)
}

func (o *OIDC) do(req *http.Request, into any) error {
	resp, err := o.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return json.Unmarshal(body, into)
}

// Begin returns the provider URL to send the browser to. The redirect is
// where the provider sends the browser back.
func (o *OIDC) Begin(ctx context.Context, redirect string) (string, error) {
	doc, err := o.document(ctx)
	if err != nil {
		return "", err
	}
	if o.RedirectURL != "" {
		redirect = o.RedirectURL
	}
	state, verifier := randomString(24), randomString(48)
	challenge := sha256.Sum256([]byte(verifier))
	o.mu.Lock()
	if o.pending == nil {
		o.pending = map[string]oidcPending{}
	}
	now := time.Now()
	for key, p := range o.pending {
		if now.After(p.expires) {
			delete(o.pending, key)
		}
	}
	o.pending[state] = oidcPending{verifier: verifier, redirect: redirect, expires: now.Add(10 * time.Minute)}
	o.mu.Unlock()

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {o.ClientID},
		"redirect_uri":          {redirect},
		"scope":                 {"openid profile email groups"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(doc.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return doc.AuthorizationEndpoint + sep + q.Encode(), nil
}

// Finish exchanges the code the provider sent back and returns who signed
// in.
func (o *OIDC) Finish(ctx context.Context, state, code string) (Identity, error) {
	o.mu.Lock()
	p, ok := o.pending[state]
	delete(o.pending, state)
	o.mu.Unlock()
	if !ok || time.Now().After(p.expires) || code == "" {
		return Identity{}, errors.New("the sign-in was not started here or took too long")
	}
	doc, err := o.document(ctx)
	if err != nil {
		return Identity{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.redirect},
		"client_id":     {o.ClientID},
		"client_secret": {o.ClientSecret},
		"code_verifier": {p.verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := o.do(req, &tok); err != nil {
		return Identity{}, err
	}
	if tok.AccessToken == "" {
		return Identity{}, errors.New("the provider returned no access token")
	}
	var claims map[string]any
	if err := o.getJSON(ctx, doc.UserinfoEndpoint, tok.AccessToken, &claims); err != nil {
		return Identity{}, err
	}
	name := ""
	for _, key := range []string{"preferred_username", "email", "sub"} {
		if v, _ := claims[key].(string); v != "" && userName.MatchString(v) {
			name = v
			break
		}
	}
	if name == "" {
		return Identity{}, errors.New("the provider gave no usable user name")
	}
	claim := o.RoleClaim
	if claim == "" {
		claim = "groups"
	}
	groups := map[string]bool{}
	switch v := claims[claim].(type) {
	case string:
		groups[v] = true
	case []any:
		for _, g := range v {
			if s, ok := g.(string); ok {
				groups[s] = true
			}
		}
	}
	role := o.DefaultRole
	switch {
	case o.AdminGroup != "" && groups[o.AdminGroup]:
		role = Admin
	case o.OperatorGroup != "" && groups[o.OperatorGroup]:
		role = Operator
	}
	if role.rank() == 0 {
		return Identity{}, fmt.Errorf("%s is not in a group that may use circadian", name)
	}
	return Identity{Name: name, Role: role, Via: "session"}, nil
}
