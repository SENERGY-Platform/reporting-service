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
	"errors"
	"fmt"
	"strings"

	"github.com/SENERGY-Platform/reporting-service/pkg/config"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
)

// NewTokenSource creates the token source that obtains user tokens from keycloak.
// With KEYCLOAK_ASSERTION_KEYS it uses the JWT authorization grant, without keys it
// falls back to the legacy token exchange. Keycloak holds the public keys itself.
func NewTokenSource(cfg *config.Config) (*jwt.JWTGrantTokenSource, error) {
	var keys jwt.AssertionKeys
	if pem := cfg.Keycloak.AssertionKeys.Value(); strings.TrimSpace(pem) != "" {
		var err error
		keys, err = jwt.LoadAssertionKeys(pem)
		if err != nil {
			return nil, fmt.Errorf("invalid KEYCLOAK_ASSERTION_KEYS: %w", err)
		}
	}
	return jwt.NewJWTGrantTokenSource(
		cfg.Keycloak.Url,
		cfg.Keycloak.ClientId,
		cfg.Keycloak.ClientSecret.Value(),
		keys,
	), nil
}

// userToken returns a token for the user from the shared token source.
func (r *Client) userToken(userId string) (jwt.Token, error) {
	if r.Tokens == nil {
		return jwt.Token{}, errors.New("no token source configured")
	}
	return r.Tokens.Token(userId)
}
