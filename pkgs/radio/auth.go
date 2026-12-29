package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	tgIssuer     = "https://oauth.telegram.org"
	tgAuthURL    = "https://oauth.telegram.org/auth"
	tgTokenURL   = "https://oauth.telegram.org/token"
	tgJWKSURL    = "https://oauth.telegram.org/.well-known/jwks.json"
	sessionCook  = "radio_session"
	oauthCook    = "radio_oauth"
	sessionTTL   = 30 * 24 * time.Hour
	oauthStateTT = 10 * time.Minute
)

type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username,omitempty"`
	Picture  string `json:"picture,omitempty"`
}

type sessionPayload struct {
	User User  `json:"u"`
	Exp  int64 `json:"exp"`
}

type oauthStatePayload struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Exp      int64  `json:"exp"`
}

type jwkDoc struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Crv string `json:"crv"`
	N   string `json:"n"`
	E   string `json:"e"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type Auth struct {
	cfg        Config
	sessionKey []byte
	httpClient *http.Client

	jwksMu      sync.RWMutex
	jwksKeys    map[string]jwkKey
	jwksFetched time.Time
}

func newAuth(cfg Config) *Auth {
	sum := sha256.Sum256([]byte("radio-session-v1:" + cfg.SessionKey))
	return &Auth{
		cfg:        cfg,
		sessionKey: sum[:],
		httpClient: &http.Client{Timeout: 10 * time.Second},
		jwksKeys:   map[string]jwkKey{},
	}
}

func (a *Auth) callbackURL() string {
	return a.cfg.BaseURL + "/auth/callback"
}

func redirectAuthError(w http.ResponseWriter, r *http.Request, title, detail string) {
	q := url.Values{}
	q.Set("auth_error", title)
	if detail != "" {
		q.Set("detail", detail)
	}
	http.Redirect(w, r, "/?"+q.Encode(), http.StatusFound)
}

func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	if a.cfg.TGClientID == "" || a.cfg.TGClientSecret == "" {
		redirectAuthError(w, r, "尚未配置登录", "服务端缺少 Telegram OIDC 参数")
		return
	}
	state, err := randomURLToken(24)
	if err != nil {
		redirectAuthError(w, r, "登录失败", "随机数生成错误")
		return
	}
	nonce, err := randomURLToken(24)
	if err != nil {
		redirectAuthError(w, r, "登录失败", "随机数生成错误")
		return
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		redirectAuthError(w, r, "登录失败", "随机数生成错误")
		return
	}

	s256 := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(s256[:])

	payload := oauthStatePayload{
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Exp:      time.Now().Add(oauthStateTT).Unix(),
	}
	token, err := a.signToken(payload)
	if err != nil {
		redirectAuthError(w, r, "登录失败", "会话签名错误")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     oauthCook,
		Value:    token,
		Path:     "/auth",
		MaxAge:   int(oauthStateTT.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.SecureCookie,
		SameSite: http.SameSiteLaxMode,
	})

	q := url.Values{}
	q.Set("client_id", a.cfg.TGClientID)
	q.Set("redirect_uri", a.callbackURL())
	q.Set("response_type", "code")
	q.Set("scope", "openid profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")

	http.Redirect(w, r, tgAuthURL+"?"+q.Encode(), http.StatusFound)
}

func (a *Auth) handleCallback(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCook,
		Value:    "",
		Path:     "/auth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.cfg.SecureCookie,
		SameSite: http.SameSiteLaxMode,
	})

	if errParam := r.URL.Query().Get("error"); errParam != "" {
		redirectAuthError(w, r, "登录已取消", errParam)
		return
	}

	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		redirectAuthError(w, r, "登录参数缺失", "缺少 code 或 state")
		return
	}

	c, err := r.Cookie(oauthCook)
	if err != nil {
		redirectAuthError(w, r, "登录会话已过期", "请重试登录")
		return
	}

	var st oauthStatePayload
	if err := a.verifyToken(c.Value, &st); err != nil || time.Now().Unix() > st.Exp {
		redirectAuthError(w, r, "登录会话无效", "请重试登录")
		return
	}
	if !hmac.Equal([]byte(st.State), []byte(state)) {
		redirectAuthError(w, r, "状态校验失败", "CSRF state 不匹配")
		return
	}

	idToken, err := a.exchangeCode(r.Context(), code, st.Verifier)
	if err != nil {
		log.Printf("telegram token exchange failed: %v", err)
		redirectAuthError(w, r, "登录验证失败", "无法向 Telegram 交换令牌")
		return
	}

	user, err := a.verifyIDToken(r.Context(), idToken, st.Nonce)
	if err != nil {
		log.Printf("telegram id_token verify failed: %v", err)
		redirectAuthError(w, r, "身份校验失败", "ID Token 校验未通过")
		return
	}

	if !a.cfg.AllowedIDs[user.ID] {
		log.Printf("denied login for non-allowlisted telegram user id=%s username=%s", user.ID, user.Username)
		redirectAuthError(w, r, "无权访问", fmt.Sprintf("Telegram ID %s 不在白名单中", user.ID))
		return
	}

	sess := sessionPayload{
		User: user,
		Exp:  time.Now().Add(sessionTTL).Unix(),
	}
	sessToken, err := a.signToken(sess)
	if err != nil {
		redirectAuthError(w, r, "登录失败", "无法签发会话")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCook,
		Value:    sessToken,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.SecureCookie,
		SameSite: http.SameSiteLaxMode,
	})

	http.Redirect(w, r, "/", http.StatusFound)
}

func (a *Auth) handleVerify(w http.ResponseWriter, r *http.Request) {
	if user, ok := a.currentUser(r); ok {
		w.Header().Set("X-Radio-User", user.ID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func (a *Auth) currentUser(r *http.Request) (User, bool) {
	c, err := r.Cookie(sessionCook)
	if err != nil {
		return User{}, false
	}
	var sess sessionPayload
	if err := a.verifyToken(c.Value, &sess); err != nil {
		return User{}, false
	}
	if time.Now().Unix() > sess.Exp || sess.User.ID == "" {
		return User{}, false
	}
	if !a.cfg.AllowedIDs[sess.User.ID] {
		return User{}, false
	}
	return sess.User, true
}

func (a *Auth) sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	return strings.EqualFold(strings.TrimRight(origin, "/"), strings.TrimRight(a.cfg.BaseURL, "/"))
}

func (a *Auth) exchangeCode(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", a.callbackURL())
	form.Set("code_verifier", verifier)
	form.Set("client_id", a.cfg.TGClientID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tgTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(a.cfg.TGClientID, a.cfg.TGClientSecret)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if out.IDToken == "" {
		return "", errors.New("missing id_token in response")
	}
	return out.IDToken, nil
}

func (a *Auth) verifyIDToken(ctx context.Context, rawJWT, expectedNonce string) (User, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return User{}, errors.New("malformed jwt")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return User{}, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return User{}, err
	}

	key, err := a.lookupJWK(ctx, hdr.Kid)
	if err != nil {
		return User{}, err
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return User{}, err
	}
	if err := verifyJWTSig(hdr.Alg, key, []byte(parts[0]+"."+parts[1]), sigBytes); err != nil {
		return User{}, err
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return User{}, err
	}
	var claims struct {
		Iss               string          `json:"iss"`
		Aud               json.RawMessage `json:"aud"`
		Sub               json.RawMessage `json:"sub"`
		ID                json.RawMessage `json:"id"`
		Nonce             string          `json:"nonce"`
		Exp               int64           `json:"exp"`
		Name              string          `json:"name"`
		PreferredUsername string          `json:"preferred_username"`
		Picture           string          `json:"picture"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return User{}, err
	}
	if claims.Iss != tgIssuer {
		return User{}, fmt.Errorf("unexpected issuer %q", claims.Iss)
	}
	if !audContains(claims.Aud, a.cfg.TGClientID) {
		return User{}, errors.New("aud mismatch")
	}
	if time.Now().Unix() > claims.Exp+60 {
		return User{}, errors.New("token expired")
	}
	if expectedNonce != "" && !hmac.Equal([]byte(claims.Nonce), []byte(expectedNonce)) {
		return User{}, errors.New("nonce mismatch")
	}

	idStr := pickTelegramUserID(parseIDClaim(claims.ID), parseIDClaim(claims.Sub))
	if idStr == "" {
		return User{}, errors.New("missing telegram user id")
	}
	log.Printf("verified telegram oidc token: id=%q sub=%q username=%q", parseIDClaim(claims.ID), parseIDClaim(claims.Sub), claims.PreferredUsername)

	name := strings.TrimSpace(claims.Name)
	if name == "" {
		name = strings.TrimSpace(claims.PreferredUsername)
	}
	if name == "" {
		name = idStr
	}

	return User{
		ID:       idStr,
		Name:     name,
		Username: claims.PreferredUsername,
		Picture:  claims.Picture,
	}, nil
}

func (a *Auth) lookupJWK(ctx context.Context, kid string) (jwkKey, error) {
	a.jwksMu.RLock()
	k, ok := a.jwksKeys[kid]
	fresh := time.Since(a.jwksFetched) < 6*time.Hour
	a.jwksMu.RUnlock()
	if ok && fresh {
		return k, nil
	}

	if err := a.refreshJWKS(ctx); err != nil {
		if ok {
			return k, nil
		}
		return jwkKey{}, err
	}

	a.jwksMu.RLock()
	defer a.jwksMu.RUnlock()
	k, ok = a.jwksKeys[kid]
	if !ok {
		return jwkKey{}, fmt.Errorf("jwk kid %q not found", kid)
	}
	return k, nil
}

func (a *Auth) refreshJWKS(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tgJWKSURL, nil)
	if err != nil {
		return err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks status %d", resp.StatusCode)
	}
	var doc jwkDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return err
	}
	keys := make(map[string]jwkKey, len(doc.Keys))
	for _, k := range doc.Keys {
		keys[k.Kid] = k
	}
	a.jwksMu.Lock()
	a.jwksKeys = keys
	a.jwksFetched = time.Now()
	a.jwksMu.Unlock()
	return nil
}

func verifyJWTSig(alg string, key jwkKey, signingInput, sig []byte) error {
	switch alg {
	case "RS256":
		nBytes, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			return err
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil {
			return err
		}
		e := 0
		for _, b := range eBytes {
			e = e<<8 | int(b)
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
		digest := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig)
	case "ES256":
		xBytes, err := base64.RawURLEncoding.DecodeString(key.X)
		if err != nil {
			return err
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(key.Y)
		if err != nil {
			return err
		}
		if len(sig) != 64 {
			return errors.New("invalid es256 signature length")
		}
		pub := &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		digest := sha256.Sum256(signingInput)
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(pub, digest[:], r, s) {
			return errors.New("es256 verify failed")
		}
		return nil
	case "EdDSA":
		xBytes, err := base64.RawURLEncoding.DecodeString(key.X)
		if err != nil {
			return err
		}
		if len(xBytes) != ed25519.PublicKeySize {
			return errors.New("invalid ed25519 key length")
		}
		if !ed25519.Verify(ed25519.PublicKey(xBytes), signingInput, sig) {
			return errors.New("ed25519 verify failed")
		}
		return nil
	default:
		return fmt.Errorf("unsupported jwt alg %q", alg)
	}
}

func parseIDClaim(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	return trimmed
}

func pickTelegramUserID(id, sub string) string {
	id = strings.TrimSpace(id)
	if id != "" && id != "null" {
		return id
	}
	sub = strings.TrimSpace(sub)
	if sub == "null" {
		return ""
	}
	return sub
}

func audContains(raw json.RawMessage, target string) bool {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == target
	}
	var multi []string
	if err := json.Unmarshal(raw, &multi); err == nil {
		for _, a := range multi {
			if a == target {
				return true
			}
		}
	}
	return false
}

func (a *Auth) signToken(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

func (a *Auth) verifyToken(token string, out any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write([]byte(parts[0]))
	expected := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("malformed signature")
	}
	if !hmac.Equal(expected, got) {
		return errors.New("invalid signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("malformed payload")
	}
	return json.Unmarshal(payload, out)
}

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	setSecurityHeaders(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
