package netactuate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func fakeJWT(claims map[string]interface{}) string {
	enc := func(v interface{}) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "RS256"}) + "." + enc(claims) + ".c2ln"
}

// fakeNetActuate answers the token exchange and records the key each request carried.
type fakeNetActuate struct {
	subjectToken string
	tokenType    string
	keys         []string
	queryKeys    []string
}

func (f *fakeNetActuate) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/iam/federation/token" {
			b, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(b))
			f.subjectToken = form.Get("subject_token")
			f.tokenType = form.Get("subject_token_type")
			w.Write([]byte(`{"result":"success","code":200,"data":{"access_token":"ntk-fed","expires_in":3600}}`))
			return
		}
		f.keys = append(f.keys, r.Header.Get("X-API-Key"))
		f.queryKeys = append(f.queryKeys, r.URL.Query().Get("key"))
		w.Write([]byte(`{"result":"success","code":200,"data":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func configure(t *testing.T, raw map[string]interface{}) (interface{}, error) {
	t.Helper()
	d := schema.TestResourceDataRaw(t, Provider().Schema, raw)
	meta, diags := providerConfigure(context.Background(), d)
	if diags.HasError() {
		return nil, &diagErr{diags[0].Summary + ": " + diags[0].Detail}
	}
	return meta, nil
}

type diagErr struct{ s string }

func (e *diagErr) Error() string { return e.s }

func clearFederationEnv(t *testing.T) {
	t.Setenv("NETACTUATE_API_KEY", "")
	t.Setenv("NETACTUATE_FEDERATION_AUDIENCE", "")
	t.Setenv("NETACTUATE_FEDERATION_TOKEN_FILE", "")
}

func TestProviderConfigureMissingKeyUnchanged(t *testing.T) {
	clearFederationEnv(t)
	_, err := configure(t, map[string]interface{}{})
	want := "Unable to create NetActuate API client: Unable to find NetActuate API key. It can be set with either NETACTUATE_API_KEY environment\nvariable or 'api_key' property"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
}

// A token file is exchanged once at configure, and calls send the issued token in X-API-Key.
func TestProviderFederationTokenFile(t *testing.T) {
	clearFederationEnv(t)
	f := &fakeNetActuate{}
	srv := f.server(t)
	idToken := fakeJWT(map[string]interface{}{"iss": "https://accounts.google.com", "sub": "123"})
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte(idToken+"\n"), 0o600)

	meta, err := configure(t, map[string]interface{}{
		"api_url":    srv.URL + "/api/",
		"api_url_v3": srv.URL,
		"federation": []interface{}{map[string]interface{}{"audience": "https://aud", "token_file": file}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.subjectToken != idToken || f.tokenType != "urn:ietf:params:oauth:token-type:id_token" {
		t.Fatalf("exchange: type=%q", f.tokenType)
	}
	clients := meta.(*ProviderClients)
	if _, err := clients.V3.ListClusterLBServices(1); err != nil {
		t.Fatal(err)
	}
	for i := range f.keys {
		if f.keys[i] != "ntk-fed" || f.queryKeys[i] != "" {
			t.Fatalf("request %d: header=%q query=%q", i, f.keys[i], f.queryKeys[i])
		}
	}
}

// NETACTUATE_FEDERATION_AUDIENCE alone fetches the token from the GCE metadata server.
func TestProviderFederationEnvAndMetadata(t *testing.T) {
	clearFederationEnv(t)
	f := &fakeNetActuate{}
	srv := f.server(t)
	var gotAudience, gotFlavor string
	md := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAudience = r.URL.Query().Get("audience")
		gotFlavor = r.Header.Get("Metadata-Flavor")
		w.Write([]byte("metadata-id-token"))
	}))
	t.Cleanup(md.Close)
	old := gceMetadataIdentityURL
	gceMetadataIdentityURL = md.URL
	t.Cleanup(func() { gceMetadataIdentityURL = old })
	t.Setenv("NETACTUATE_FEDERATION_AUDIENCE", "https://aud/env")

	if _, err := configure(t, map[string]interface{}{"api_url": srv.URL + "/api/", "api_url_v3": srv.URL}); err != nil {
		t.Fatal(err)
	}
	if gotAudience != "https://aud/env" || gotFlavor != "Google" || f.subjectToken != "metadata-id-token" {
		t.Fatalf("metadata request: audience=%q flavor=%q subject=%q", gotAudience, gotFlavor, f.subjectToken)
	}
}

func TestProviderFederationConflictsWithKey(t *testing.T) {
	clearFederationEnv(t)
	t.Setenv("NETACTUATE_FEDERATION_AUDIENCE", "https://aud")
	_, err := configure(t, map[string]interface{}{"api_key": "k"})
	if err == nil || !strings.Contains(err.Error(), "federation (from NETACTUATE_FEDERATION_AUDIENCE) and an API key (from the api_key property)") {
		t.Fatalf("config key: %v", err)
	}
	t.Setenv("NETACTUATE_API_KEY", "k")
	_, err = configure(t, map[string]interface{}{})
	if err == nil || !strings.Contains(err.Error(), "NETACTUATE_API_KEY") {
		t.Fatalf("env key: %v", err)
	}
}

func TestProviderFederationNeedsAudience(t *testing.T) {
	clearFederationEnv(t)
	_, err := configure(t, map[string]interface{}{"federation": []interface{}{map[string]interface{}{}}})
	if err == nil || !strings.Contains(err.Error(), "needs an audience") {
		t.Fatalf("got %v", err)
	}
}

func TestProviderFederationRefused(t *testing.T) {
	clearFederationEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"result":"error","message":"Subject token is invalid","code":403}`))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte(fakeJWT(map[string]interface{}{"iss": "accounts.google.com"})), 0o600)
	_, err := configure(t, map[string]interface{}{
		"api_url":    srv.URL + "/api/",
		"federation": []interface{}{map[string]interface{}{"audience": "https://aud", "token_file": file}},
	})
	if err == nil || !strings.Contains(err.Error(), "Subject token is invalid") || !strings.Contains(err.Error(), "last_exchange") {
		t.Fatalf("got %v", err)
	}
}

func TestProviderFederationBadTokenFileHasNoExchangeHint(t *testing.T) {
	clearFederationEnv(t)
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte("not-a-jwt"), 0o600)
	_, err := configure(t, map[string]interface{}{
		"api_url":    "http://127.0.0.1:1/api/",
		"federation": []interface{}{map[string]interface{}{"audience": "https://aud", "token_file": file}},
	})
	if err == nil || !strings.Contains(err.Error(), "not a JWT") || strings.Contains(err.Error(), "last_exchange") {
		t.Fatalf("got %v", err)
	}
}

func TestGoogleTokenType(t *testing.T) {
	cases := map[string]string{
		fakeJWT(map[string]interface{}{"iss": "https://accounts.google.com"}):             "urn:ietf:params:oauth:token-type:id_token",
		fakeJWT(map[string]interface{}{"iss": "ci@project.iam.gserviceaccount.com"}):      "urn:ietf:params:oauth:token-type:jwt",
		fakeJWT(map[string]interface{}{"iss": "https://token.actions.githubusercontent"}): "",
		"not-a-jwt": "",
	}
	for token, want := range cases {
		got, err := googleTokenType(token)
		if got != want || (want == "") != (err != nil) {
			t.Fatalf("%q: got %q, %v", token[:10], got, err)
		}
	}
}

func TestProviderUseHeader(t *testing.T) {
	clearFederationEnv(t)
	f := &fakeNetActuate{}
	srv := f.server(t)
	meta, err := configure(t, map[string]interface{}{"api_key": "k", "use_header": true, "api_url": srv.URL + "/api/", "api_url_v3": srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	meta.(*ProviderClients).V3.ListClusterLBServices(1)
	for i := range f.keys {
		if f.keys[i] != "k" || f.queryKeys[i] != "" {
			t.Fatalf("request %d: header=%q query=%q", i, f.keys[i], f.queryKeys[i])
		}
	}
	if len(f.keys) < 2 {
		t.Fatalf("expected v2 and v3 requests, got %d", len(f.keys))
	}
}

func TestProviderFederationTokenFileEnvOnly(t *testing.T) {
	clearFederationEnv(t)
	f := &fakeNetActuate{}
	srv := f.server(t)
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte(fakeJWT(map[string]interface{}{"iss": "ci@p.iam.gserviceaccount.com"})), 0o600)
	t.Setenv("NETACTUATE_FEDERATION_TOKEN_FILE", file)
	if _, err := configure(t, map[string]interface{}{"api_url": srv.URL + "/api/", "api_url_v3": srv.URL}); err != nil {
		t.Fatal(err)
	}
	if f.tokenType != "urn:ietf:params:oauth:token-type:jwt" {
		t.Fatalf("token type %q", f.tokenType)
	}
}

// writeTokenCommand writes a script that prints token and records each run.
func writeTokenCommand(t *testing.T, token string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "token"), []byte(token+"\n"), 0o600)
	runs := filepath.Join(dir, "runs")
	script := filepath.Join(dir, "token.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho \"$NETACTUATE_FEDERATION_AUDIENCE\" >> "+runs+"\ncat "+filepath.Join(dir, "token")+"\n"), 0o700)
	return script, runs
}

func TestProviderFederationTokenCommand(t *testing.T) {
	clearFederationEnv(t)
	f := &fakeNetActuate{}
	srv := f.server(t)
	saJWT := fakeJWT(map[string]interface{}{"iss": "ci@project.iam.gserviceaccount.com", "jti": "1"})
	script, runs := writeTokenCommand(t, saJWT)

	_, err := configure(t, map[string]interface{}{
		"api_url":    srv.URL + "/api/",
		"api_url_v3": srv.URL,
		"federation": []interface{}{map[string]interface{}{"audience": "https://aud", "token_command": []interface{}{script}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.subjectToken != saJWT || f.tokenType != "urn:ietf:params:oauth:token-type:jwt" {
		t.Fatalf("exchange: type=%q", f.tokenType)
	}
	if b, _ := os.ReadFile(runs); string(b) != "https://aud\n" {
		t.Fatalf("command runs/audience: %q", b)
	}
}

func TestFederationTokenCommandRunsForEveryExchange(t *testing.T) {
	script, runs := writeTokenCommand(t, fakeJWT(map[string]interface{}{"iss": "https://accounts.google.com"}))
	get := commandSubjectToken([]string{script}, "https://aud")
	for i := 0; i < 2; i++ {
		if _, typ, err := get(context.Background()); err != nil || typ != "urn:ietf:params:oauth:token-type:id_token" {
			t.Fatalf("run %d: %q %v", i, typ, err)
		}
	}
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "\n") != 2 {
		t.Fatalf("want 2 runs, got %q", b)
	}
}

func TestFederationTokenCommandFailures(t *testing.T) {
	dir := t.TempDir()
	fail := filepath.Join(dir, "fail.sh")
	os.WriteFile(fail, []byte("#!/bin/sh\necho secret-on-stdout\necho 'not logged in' >&2\nexit 3\n"), 0o700)
	empty := filepath.Join(dir, "empty.sh")
	os.WriteFile(empty, []byte("#!/bin/sh\nexit 0\n"), 0o700)

	_, _, err := commandSubjectToken([]string{fail}, "")(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "not logged in") || strings.Contains(err.Error(), "secret-on-stdout") {
		t.Fatalf("failing command: %v", err)
	}
	if _, _, err := commandSubjectToken([]string{empty}, "")(context.Background()); err == nil || !strings.Contains(err.Error(), "printed no token") {
		t.Fatalf("empty output: %v", err)
	}
	if _, _, err := commandSubjectToken([]string{filepath.Join(dir, "missing")}, "")(context.Background()); err == nil {
		t.Fatal("missing command must fail")
	}
}

func TestProviderFederationTokenCommandConflictsWithFile(t *testing.T) {
	diags := Provider().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{
		"federation": []interface{}{map[string]interface{}{"token_file": "google-id-token", "token_command": []interface{}{"x"}}},
	}))
	if !diags.HasError() {
		t.Fatal("token_file with token_command must be refused")
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cmd.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A child that keeps standard output open doesn't outlast the timeout.
func TestFederationTokenCommandTimeoutWithChild(t *testing.T) {
	old := federationTokenCommandTimeout
	federationTokenCommandTimeout = 500 * time.Millisecond
	t.Cleanup(func() { federationTokenCommandTimeout = old })
	script := writeScript(t, "sleep 20 &\nwait\n")

	start := time.Now()
	_, _, err := commandSubjectToken([]string{script}, "")(context.Background())
	if err == nil || !strings.Contains(err.Error(), "did not finish within") {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("returned after %s", took)
	}
}

func TestFederationTokenCommandRedactsStderrAndNamesCommand(t *testing.T) {
	jwt := fakeJWT(map[string]interface{}{"iss": "https://accounts.google.com"})
	script := writeScript(t, "echo \"+ TOKEN="+jwt+"\" >&2\nexit 1\n")
	_, _, err := commandSubjectToken([]string{script}, "")(context.Background())
	if err == nil || strings.Contains(err.Error(), jwt) || !strings.Contains(err.Error(), "<token>") || !strings.Contains(err.Error(), script) {
		t.Fatalf("got %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if _, _, err := commandSubjectToken([]string{missing}, "")(context.Background()); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing command: %v", err)
	}
}

func TestProviderFederationTokenCommandOverridesEnvFileWithoutAudience(t *testing.T) {
	clearFederationEnv(t)
	t.Setenv("NETACTUATE_FEDERATION_TOKEN_FILE", filepath.Join(t.TempDir(), "absent"))
	f := &fakeNetActuate{}
	srv := f.server(t)
	saJWT := fakeJWT(map[string]interface{}{"iss": "ci@project.iam.gserviceaccount.com"})
	script, _ := writeTokenCommand(t, saJWT)

	_, err := configure(t, map[string]interface{}{
		"api_url":    srv.URL + "/api/",
		"api_url_v3": srv.URL,
		"federation": []interface{}{map[string]interface{}{"token_command": []interface{}{script}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.subjectToken != saJWT {
		t.Fatal("the command's token was not exchanged")
	}
}

func TestProviderFederationTokenCommandRejectsEmptyElement(t *testing.T) {
	diags := Provider().Validate(terraform.NewResourceConfigRaw(map[string]interface{}{
		"federation": []interface{}{map[string]interface{}{"token_command": []interface{}{""}}},
	}))
	if !diags.HasError() {
		t.Fatal("an empty command must be refused")
	}
}
