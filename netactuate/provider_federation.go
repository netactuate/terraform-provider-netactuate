package netactuate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

var gceMetadataIdentityURL = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity"

func federationSchema() *schema.Schema {
	return &schema.Schema{
		Type:     schema.TypeList,
		Optional: true,
		MaxItems: 1,
		Description: "Authenticate with a Google identity instead of an API key: the provider exchanges a Google token " +
			"for a short-lived API token, sent in the X-API-Key header, and renews it as needed. Also enabled by " +
			"NETACTUATE_FEDERATION_AUDIENCE or NETACTUATE_FEDERATION_TOKEN_FILE. Cannot be combined with an API key",
		Elem: &schema.Resource{
			Schema: map[string]*schema.Schema{
				"audience": {
					Type:        schema.TypeString,
					Optional:    true,
					Description: "The federated identity's audience, needed to get a token from the GCE metadata server. Defaults to NETACTUATE_FEDERATION_AUDIENCE",
				},
				"token_file": {
					Type:          schema.TypeString,
					Optional:      true,
					ConflictsWith: []string{"federation.0.token_command"},
					Description: "File holding a Google ID token or a service account JWT, read again at each renewal. " +
						"Defaults to NETACTUATE_FEDERATION_TOKEN_FILE; without it, the token comes from the GCE metadata server",
				},
				"token_command": {
					Type:          schema.TypeList,
					Optional:      true,
					MinItems:      1,
					Elem:          &schema.Schema{Type: schema.TypeString, ValidateDiagFunc: validation.ToDiagFunc(validation.StringIsNotEmpty)},
					ConflictsWith: []string{"federation.0.token_file"},
					Description: "Command and arguments, run without a shell before every exchange, that print a Google ID token " +
						"or a newly signed service account JWT on standard output. It gets the audience in " +
						"NETACTUATE_FEDERATION_AUDIENCE (empty when no audience is set) and must finish within 30 seconds",
				},
			},
		},
	}
}

type federationConfig struct {
	audience     string
	tokenFile    string
	tokenCommand []string
	source       string
}

// readFederationConfig returns the federation settings, or nil when federation is not configured.
func readFederationConfig(d *schema.ResourceData) *federationConfig {
	cfg := &federationConfig{
		audience:  os.Getenv("NETACTUATE_FEDERATION_AUDIENCE"),
		tokenFile: os.Getenv("NETACTUATE_FEDERATION_TOKEN_FILE"),
	}
	cfg.source = "NETACTUATE_FEDERATION_AUDIENCE"
	if cfg.audience == "" {
		cfg.source = "NETACTUATE_FEDERATION_TOKEN_FILE"
	}
	block, hasBlock := d.GetOk("federation")
	if hasBlock {
		cfg.source = "the federation block"
		if list := block.([]interface{}); len(list) > 0 && list[0] != nil {
			m := list[0].(map[string]interface{})
			if v := m["audience"].(string); v != "" {
				cfg.audience = v
			}
			if v := m["token_file"].(string); v != "" {
				cfg.tokenFile = v
			}
			if v, ok := m["token_command"].([]interface{}); ok && len(v) > 0 {
				cfg.tokenFile = ""
				for _, a := range v {
					s, _ := a.(string)
					cfg.tokenCommand = append(cfg.tokenCommand, s)
				}
			}
		}
	}
	if !hasBlock && cfg.audience == "" && cfg.tokenFile == "" {
		return nil
	}
	return cfg
}

// subjectTokenFunc returns where the Google token comes from: the token command, the token file, or the GCE metadata server.
func (cfg *federationConfig) subjectTokenFunc() gona.SubjectTokenFunc {
	if len(cfg.tokenCommand) > 0 {
		return commandSubjectToken(cfg.tokenCommand, cfg.audience)
	}
	if cfg.tokenFile != "" {
		path := cfg.tokenFile
		return func(ctx context.Context) (string, string, error) {
			b, err := os.ReadFile(path)
			if err != nil {
				return "", "", fmt.Errorf("read federation token_file: %w", err)
			}
			token := strings.TrimSpace(string(b))
			tokenType, err := googleTokenType(token)
			if err != nil {
				return "", "", fmt.Errorf("federation token_file %s: %w", path, err)
			}
			return token, tokenType, nil
		}
	}
	audience := cfg.audience
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	return func(ctx context.Context) (string, string, error) {
		u := gceMetadataIdentityURL + "?" + url.Values{"audience": {audience}, "format": {"full"}}.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return "", "", err
		}
		req.Header.Set("Metadata-Flavor", "Google")
		resp, err := client.Do(req)
		if err != nil {
			return "", "", fmt.Errorf("could not reach the GCE metadata server (not on GCP? set federation token_file or token_command): %w", err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", "", fmt.Errorf("read GCE metadata identity token: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", fmt.Errorf("GCE metadata server refused the identity token request: HTTP %d", resp.StatusCode)
		}
		return strings.TrimSpace(string(b)), gona.FederationSubjectTokenTypeIDToken, nil
	}
}

// googleTokenType tells a Google ID token from a JWT a service account signed itself, by its issuer.
func googleTokenType(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", fmt.Errorf("not a JWT")
	}
	var claims struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("not a JWT")
	}
	switch {
	case claims.Iss == "https://accounts.google.com" || claims.Iss == "accounts.google.com":
		return gona.FederationSubjectTokenTypeIDToken, nil
	case strings.HasSuffix(claims.Iss, ".gserviceaccount.com"):
		return gona.FederationSubjectTokenTypeJWT, nil
	}
	return "", fmt.Errorf("issuer %q is neither Google nor a Google service account", claims.Iss)
}

var federationTokenCommandTimeout = 30 * time.Second

var jwtPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)

// commandSubjectToken runs the token command for every exchange and takes the token from its standard output.
func commandSubjectToken(command []string, audience string) gona.SubjectTokenFunc {
	return func(parent context.Context) (string, string, error) {
		ctx, cancel := context.WithTimeout(parent, federationTokenCommandTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, command[0], command[1:]...)
		cmd.Env = append(os.Environ(), "NETACTUATE_FEDERATION_AUDIENCE="+audience)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.WaitDelay = 5 * time.Second
		if err := cmd.Run(); err != nil {
			switch {
			case parent.Err() != nil:
				err = parent.Err()
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				err = fmt.Errorf("did not finish within %s", federationTokenCommandTimeout)
			}
			return "", "", fmt.Errorf("federation token_command %s: %w%s", command[0], err, commandStderrTail(stderr.String()))
		}
		token := strings.TrimSpace(stdout.String())
		if token == "" {
			return "", "", fmt.Errorf("federation token_command %s printed no token%s", command[0], commandStderrTail(stderr.String()))
		}
		tokenType, err := googleTokenType(token)
		if err != nil {
			return "", "", fmt.Errorf("federation token_command %s: %w", command[0], err)
		}
		return token, tokenType, nil
	}
}

func commandStderrTail(s string) string {
	s = strings.TrimSpace(jwtPattern.ReplaceAllString(s, "<token>"))
	if s == "" {
		return ""
	}
	if len(s) > 300 {
		s = "..." + s[len(s)-300:]
	}
	return ": " + s
}
