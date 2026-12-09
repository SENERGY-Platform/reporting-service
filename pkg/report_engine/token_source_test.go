/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */
package report_engine

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sb_config_types "github.com/SENERGY-Platform/go-service-base/config-hdl/types"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
)

func testAssertionKeyPem(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestNewTokenSourceWithKeysUsesTheJWTGrant(t *testing.T) {
	var form map[string][]string
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": testToken(t, "user-1")[len("Bearer "):],
			"expires_in":   300,
		})
	}))
	defer keycloak.Close()

	cfg := &config.Config{Keycloak: config.KeycloakConfig{
		Url:          keycloak.URL,
		ClientId:     "reporting-service",
		ClientSecret: "secret",
	}}
	cfg.Keycloak.AssertionKeys = secret(testAssertionKeyPem(t))

	tokens, err := NewTokenSource(cfg)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Token("user-1")
	if err != nil {
		t.Fatal(err)
	}
	if token.Sub != "user-1" {
		t.Errorf("sub = %q", token.Sub)
	}
	if got := form["grant_type"]; len(got) != 1 || got[0] != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Errorf("grant_type = %v", got)
	}
	if got := form["client_id"]; len(got) != 1 || got[0] != "reporting-service" {
		t.Errorf("client_id = %v", got)
	}
	if len(form["assertion"]) != 1 {
		t.Fatalf("assertion = %v", form["assertion"])
	}
	parts := strings.Split(form["assertion"][0], ".")
	if len(parts) != 3 {
		t.Fatalf("assertion is not a jwt: %v", form["assertion"])
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "user-1" || claims["iss"] != "https://jwt-grant.invalid/reporting-service" {
		t.Errorf("unexpected assertion claims %v", claims)
	}
}

func TestNewTokenSourceWithoutKeysUsesTheLegacyExchange(t *testing.T) {
	var form map[string][]string
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": testToken(t, "user-1")[len("Bearer "):],
			"expires_in":   300,
		})
	}))
	defer keycloak.Close()
	tokens, err := NewTokenSource(&config.Config{Keycloak: config.KeycloakConfig{Url: keycloak.URL, ClientId: "reporting-service", ClientSecret: "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Token("user-1"); err != nil {
		t.Fatal(err)
	}
	if got := form["grant_type"]; len(got) != 1 || got[0] == "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Errorf("grant_type = %v, expected the legacy token exchange", got)
	}
	if _, ok := form["assertion"]; ok {
		t.Error("expected no assertion without keys")
	}
}

func TestNewTokenSourceRejectsInvalidKeys(t *testing.T) {
	cfg := &config.Config{Keycloak: config.KeycloakConfig{}}
	cfg.Keycloak.AssertionKeys = secret("not a pem")
	if _, err := NewTokenSource(cfg); err == nil {
		t.Error("expected an error for invalid keys")
	}
}

func secret(v string) sb_config_types.Secret { return sb_config_types.Secret(v) }
