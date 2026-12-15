package gate

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCreateAppJWTSupportsPKCS1AndPKCS8RSAPrivateKeys(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string][]byte{
		"PKCS1": x509.MarshalPKCS1PrivateKey(key),
	}
	keys["PKCS8"], err = x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	for encoding, data := range keys {
		t.Run(encoding, func(t *testing.T) {
			blockType := "PRIVATE KEY"
			if encoding == "PKCS1" {
				blockType = "RSA PRIVATE KEY"
			}
			privateKey := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: data})
			token, err := CreateAppJWT("app-client-id", string(privateKey), now)
			if err != nil {
				t.Fatalf("CreateAppJWT() error = %v", err)
			}
			parts := strings.Split(token, ".")
			if len(parts) != 3 {
				t.Fatalf("CreateAppJWT() returned %d JWT parts, want 3", len(parts))
			}
			var header map[string]string
			if err := decodeJWTPart(parts[0], &header); err != nil {
				t.Fatal(err)
			}
			if header["alg"] != "RS256" || header["typ"] != "JWT" {
				t.Fatalf("JWT header = %#v, want RS256 JWT", header)
			}
			var claims struct {
				IssuedAt  int64  `json:"iat"`
				ExpiresAt int64  `json:"exp"`
				Issuer    string `json:"iss"`
			}
			if err := decodeJWTPart(parts[1], &claims); err != nil {
				t.Fatal(err)
			}
			if claims != (struct {
				IssuedAt  int64  `json:"iat"`
				ExpiresAt int64  `json:"exp"`
				Issuer    string `json:"iss"`
			}{now.Unix() - 60, now.Unix() + 300, "app-client-id"}) {
				t.Fatalf("JWT claims = %#v, unexpected claims", claims)
			}
			signature, err := base64.RawURLEncoding.DecodeString(parts[2])
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
				t.Fatalf("JWT signature is invalid: %v", err)
			}
			if encoding == "PKCS8" {
				escapedNewlines := strings.ReplaceAll(string(privateKey), "\n", `\n`)
				if _, err := CreateAppJWT("app-client-id", escapedNewlines, now); err != nil {
					t.Fatalf("CreateAppJWT() rejected escaped PEM newlines: %v", err)
				}
			}
		})
	}
}

func TestCreateAppJWTRejectsUnsupportedOrMalformedKeys(t *testing.T) {
	ecdsaKey, err := ecdsaTestPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, privateKey := range map[string]string{
		"not PEM":          "private-key-canary",
		"non-RSA PKCS8":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecdsaKey})),
		"encrypted marker": "-----BEGIN ENCRYPTED PRIVATE KEY-----\ninvalid\n-----END ENCRYPTED PRIVATE KEY-----",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := CreateAppJWT("app-client-id", privateKey, time.Unix(1_700_000_000, 0)); err == nil {
				t.Fatal("CreateAppJWT() accepted an unsupported key")
			}
		})
	}
}

func TestVerifyPreflightInstallationRequiresActiveOrganizationAllRepoScope(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateKeyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKeyDER}))
	getenv := mapGetenv(map[string]string{
		"OCTOSTATE_PREFLIGHT_APP_CLIENT_ID":   "app-client-id",
		"OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": privateKey,
		"OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
		"GITHUB_API_URL":                      "https://api.github.com",
	})
	var requestURL, authorization string
	client := httpClientWithResponse(t, `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":null}`, func(request *http.Request) {
		requestURL = request.URL.String()
		authorization = request.Header.Get("Authorization")
	})
	if err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0)); err != nil {
		t.Fatalf("verifyPreflightInstallation() error = %v", err)
	}
	if requestURL != "https://api.github.com/app/installations/12345" {
		t.Fatalf("installation request URL = %q", requestURL)
	}
	if !strings.HasPrefix(authorization, "Bearer ") {
		t.Fatalf("installation request authorization = %q, want bearer App JWT", authorization)
	}
}

func TestVerifyPreflightInstallationRequiresExplicitUnsuspendedEvidence(t *testing.T) {
	for name, testCase := range map[string]struct {
		response   string
		wantAccept bool
	}{
		"explicit null": {
			response:   `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":null}`,
			wantAccept: true,
		},
		"missing field": {
			response: `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all"}`,
		},
		"malformed boolean": {
			response: `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":false}`,
		},
		"malformed object": {
			response: `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":{}}`,
		},
		"malformed JSON": {
			response: `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":`,
		},
		"non-null timestamp": {
			response: `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":"2026-01-01T00:00:00Z"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			getenv, client := testPreflightInstallation(t, testCase.response)
			err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0))
			if testCase.wantAccept && err != nil {
				t.Fatalf("verifyPreflightInstallation() rejected an explicitly active installation: %v", err)
			}
			if !testCase.wantAccept && err == nil {
				t.Fatal("verifyPreflightInstallation() accepted an installation without explicit evidence that it is active")
			}
		})
	}
}

func TestVerifyPreflightInstallationRejectsHTTPBeforeSendingJWT(t *testing.T) {
	getenv, client := testPreflightInstallationAtURL(t, "", "http://api.github.com")
	var requests int
	client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    request,
		}, nil
	})

	if err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0)); err == nil {
		t.Fatal("verifyPreflightInstallation() accepted an HTTP API URL")
	}
	if requests != 0 {
		t.Fatalf("made %d API requests over HTTP, want no request", requests)
	}
}

func TestVerifyPreflightInstallationRejectsRedirectsWithoutForwardingJWT(t *testing.T) {
	for name, location := range map[string]string{
		"HTTP downgrade":         "http://api.github.com/app/installations/12345",
		"foreign HTTPS endpoint": "https://attacker.example/app/installations/12345",
	} {
		t.Run(name, func(t *testing.T) {
			getenv, client := testPreflightInstallation(t, `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":null}`)
			var requests int
			var httpAuthorization string
			client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
				requests++
				if request.URL.Scheme == "http" {
					httpAuthorization = request.Header.Get("Authorization")
				}
				response := &http.Response{Header: make(http.Header), Request: request}
				if requests == 1 {
					response.StatusCode = http.StatusFound
					response.Header.Set("Location", location)
					response.Body = io.NopCloser(strings.NewReader(""))
					return response, nil
				}
				response.StatusCode = http.StatusOK
				response.Body = io.NopCloser(strings.NewReader(`{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":null}`))
				return response, nil
			})

			if err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0)); err == nil {
				t.Fatal("verifyPreflightInstallation() accepted a redirect")
			}
			if requests != 1 {
				t.Fatalf("made %d requests, want only the initial HTTPS request", requests)
			}
			if httpAuthorization != "" {
				t.Fatalf("sent authorization header over HTTP: %q", httpAuthorization)
			}
		})
	}
}

func TestVerifyPreflightInstallationRejectsNarrowOrUntrustedInstallations(t *testing.T) {
	for name, response := range map[string]string{
		"selected repositories": `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"selected","suspended_at":null}`,
		"wrong organization":    `{"account":{"login":"another-org"},"target_type":"Organization","repository_selection":"all","suspended_at":null}`,
		"user installation":     `{"account":{"login":"orang-gaboets"},"target_type":"User","repository_selection":"all","suspended_at":null}`,
		"suspended":             `{"account":{"login":"orang-gaboets"},"target_type":"Organization","repository_selection":"all","suspended_at":"2026-01-01T00:00:00Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			getenv, client := testPreflightInstallation(t, response)
			if err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0)); err == nil {
				t.Fatal("verifyPreflightInstallation() accepted an unsupported installation")
			}
		})
	}
}

func TestVerifyPreflightInstallationSanitizesAPIFailures(t *testing.T) {
	getenv, client := testPreflightInstallation(t, "private-installation-canary")
	client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("private-installation-canary")),
			Request:    request,
		}, nil
	})
	err := verifyPreflightInstallation(context.Background(), getenv, client, time.Unix(1_700_000_000, 0))
	if err == nil || strings.Contains(err.Error(), "private-installation-canary") {
		t.Fatalf("verifyPreflightInstallation() error = %v, want sanitized failure", err)
	}
}

func testPreflightInstallation(t *testing.T, response string) (func(string) string, *http.Client) {
	return testPreflightInstallationAtURL(t, response, "https://api.github.com")
}

func testPreflightInstallationAtURL(t *testing.T, response, apiURL string) (func(string) string, *http.Client) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	getenv := mapGetenv(map[string]string{
		"OCTOSTATE_PREFLIGHT_APP_CLIENT_ID":   "app-client-id",
		"OCTOSTATE_PREFLIGHT_APP_PRIVATE_KEY": privateKey,
		"OCTOSTATE_PREFLIGHT_INSTALLATION_ID": "12345",
		"GITHUB_API_URL":                      apiURL,
	})
	return getenv, httpClientWithResponse(t, response, nil)
}

func httpClientWithResponse(t *testing.T, body string, inspect func(*http.Request)) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(request)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    request,
		}, nil
	})}
}

func mapGetenv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func ecdsaTestPrivateKey() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return x509.MarshalPKCS8PrivateKey(key)
}

func decodeJWTPart(part string, output any) error {
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, output)
}
