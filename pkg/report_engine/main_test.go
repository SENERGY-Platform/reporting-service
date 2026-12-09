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
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/config"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
	"go.mongodb.org/mongo-driver/bson"
)

// testDatabase keeps the integration tests away from the database the service
// uses, so running them can never delete real reports.
const testDatabase = "reporting_test"

func TestMain(m *testing.M) {
	util.InitStructLogger("error")
	code := m.Run()
	if DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), dbOpTimeout)
		if err := DB.Database(testDatabase).Drop(ctx); err != nil {
			_, _ = os.Stderr.WriteString("could not drop test database: " + err.Error() + "\n")
		}
		cancel()
	}
	os.Exit(code)
}

func mongoURL() string {
	if url := os.Getenv("MONGO_TEST_URL"); url != "" {
		return url
	}
	return "mongodb://localhost:27017"
}

var (
	initDBOnce sync.Once
	initDBErr  error
)

// requireMongo connects to a real mongodb and empties the test collections. It
// skips when no mongodb is reachable, unless REQUIRE_MONGO is set, which is how CI
// makes sure these tests are not quietly skipped there.
func requireMongo(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping test that needs mongodb")
	}
	initDBOnce.Do(func() {
		initDBErr = InitDB(&config.Config{MongoUrl: mongoURL(), MongoDatabase: testDatabase})
	})
	if initDBErr != nil {
		if os.Getenv("REQUIRE_MONGO") != "" {
			t.Fatalf("no mongodb at %s: %v", mongoURL(), initDBErr)
		}
		t.Skipf("no mongodb at %s: %v", mongoURL(), initDBErr)
	}
	ctx, cancel := dbCtx()
	defer cancel()
	for _, col := range []string{"reports", "report_jobs"} {
		if _, err := DB.Database(testDatabase).Collection(col).DeleteMany(ctx, bson.M{}); err != nil {
			t.Fatalf("could not clear %s: %v", col, err)
		}
	}
}

// testToken builds an unsigned token for the given user. jwt.Parse does not verify
// signatures, so this is enough to exercise everything that reads the user id.
func testToken(t *testing.T, userId string) string {
	t.Helper()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("could not encode token part: %v", err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	header := enc(map[string]string{"alg": "none", "typ": "JWT"})
	payload := enc(map[string]any{"sub": userId, "preferred_username": userId})
	return "Bearer " + header + "." + payload + ".c2lnbmF0dXJl" // base64url, golang-jwt v5 decodes the segment without verifying it
}

// keycloakStub answers the token exchange call of a report job worker with a token
// for the requested subject.
func keycloakStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		userId := r.PostForm.Get("requested_subject")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": testToken(t, userId)[len("Bearer "):],
			"expires_in":   300,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeDriver is a ReportingDriver that records what it was asked to render instead
// of talking to jsreport.
type fakeDriver struct {
	mu        sync.Mutex
	rendered  []fakeRender
	renderErr error
	// renderDelay simulates a report that takes a while to build.
	renderDelay time.Duration
	deleted     []string
	// nothingToSend makes every render come back flagged as having nothing to report.
	nothingToSend bool
}

type fakeRender struct {
	FileId       string
	ReportName   string
	TemplateName string
	Data         map[string]interface{}
}

func (d *fakeDriver) CreateReport(reportName string, templateName string, data map[string]interface{}, _ string) (string, string, string, bool, error) {
	if d.renderDelay > 0 {
		time.Sleep(d.renderDelay)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.renderErr != nil {
		return "", "", "", false, d.renderErr
	}
	render := fakeRender{
		FileId:       "file-" + reportName + "-" + time.Now().Format("150405.000000000"),
		ReportName:   reportName,
		TemplateName: templateName,
		Data:         data,
	}
	d.rendered = append(d.rendered, render)
	return render.FileId, "application/pdf", "link/" + render.FileId, d.nothingToSend, nil
}

func (d *fakeDriver) renders() []fakeRender {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]fakeRender(nil), d.rendered...)
}

func (d *fakeDriver) GetTemplates(string) ([]lib.Template, error) {
	return nil, nil
}

func (d *fakeDriver) GetTemplateById(string, string) (lib.Template, error) {
	return lib.Template{}, nil
}

func (d *fakeDriver) GetReportContent(reportId string, _ string) ([]byte, string, string, error) {
	return []byte("content of " + reportId), "application/pdf", "pdf", nil
}

func (d *fakeDriver) DeleteCreatedReportFile(reportId string, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deleted = append(d.deleted, reportId)
	return nil
}

func (d *fakeDriver) GetTemplatePreview(id string, _ string) ([]byte, string, string, error) {
	return []byte("preview of " + id), "application/pdf", "pdf", nil
}

// testClient builds a Client whose report rendering and token exchange are stubbed.
func testClient(t *testing.T, driver *fakeDriver) *Client {
	t.Helper()
	return testClientWithPermissions(t, driver, newPermissionsStub())
}

func testClientWithPermissions(t *testing.T, driver ReportingDriver, permissions Permissions) *Client {
	t.Helper()
	keycloak := keycloakStub(t)
	cfg := &config.Config{
		Keycloak: config.KeycloakConfig{
			Url:          keycloak.URL,
			ClientId:     "reporting-service",
			ClientSecret: "secret",
		},
		SchedulerTickerDuration: "1m",
		ReportJobWorkers:        1,
		ReportJobStaleAfter:     "2m",
		ReportJobRetention:      "168h",
	}
	tokens, err := NewTokenSource(cfg)
	if err != nil {
		t.Fatalf("could not create token source: %v", err)
	}
	return &Client{
		Driver:      driver,
		Permissions: permissions,
		Config:      cfg,
		Tokens:      tokens,
		jobs:        newJobQueue()}
}

// permissionsStub stands in for permissions-v2. It keeps the entries that were
// written and answers a check from them, so a test sees the same separation between
// users that the real service does.
type permissionsStub struct {
	mu sync.Mutex
	// resources is topic -> resource id -> entry.
	resources map[string]map[string]permV2.ResourcePermissions
	topics    []string
	removed   []string
	// failErr, when set, makes every call fail with failCode.
	failErr  error
	failCode int
	// setErr, when set, makes only SetPermission fail.
	setErr error
	// getErr, when set, fails the lookup of a single entry with getCode.
	getErr  error
	getCode int
	// appearing are the ids GetResource reports an entry for although none was
	// written, which is what an entry that appears after a listing looks like.
	appearing map[string]bool
	// listErr and multiCheckErr fail one lookup each. permissions-v2 answers the list
	// of accessible ids and a check of several ids through two separate requests, so
	// one of them can fail while the other still answers.
	listErr       error
	multiCheckErr error
	// existingTopics are the topics that are registered already.
	existingTopics map[string]bool
}

func newPermissionsStub() *permissionsStub {
	return &permissionsStub{
		resources:      map[string]map[string]permV2.ResourcePermissions{},
		existingTopics: map[string]bool{},
	}
}

func (p *permissionsStub) GetTopic(_ string, id string) (permV2.Topic, error, int) {
	if p.failErr != nil {
		return permV2.Topic{}, p.failErr, p.failCode
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.existingTopics[id] {
		return permV2.Topic{}, errors.New("topic does not exist"), http.StatusNotFound
	}
	return permV2.Topic{Id: id}, nil, http.StatusOK
}

func (p *permissionsStub) SetTopic(_ string, topic permV2.Topic) (permV2.Topic, error, int) {
	if p.failErr != nil {
		return permV2.Topic{}, p.failErr, p.failCode
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.topics = append(p.topics, topic.Id)
	p.existingTopics[topic.Id] = true
	return topic, nil, http.StatusOK
}

func (p *permissionsStub) SetPermission(_ string, topicId string, id string, permissions permV2.ResourcePermissions) (permV2.ResourcePermissions, error, int) {
	if p.failErr != nil {
		return permV2.ResourcePermissions{}, p.failErr, p.failCode
	}
	if p.setErr != nil {
		return permV2.ResourcePermissions{}, p.setErr, http.StatusInternalServerError
	}
	if !permissions.Valid() {
		return permV2.ResourcePermissions{}, errors.New("a resource needs a user who may administrate it"), http.StatusBadRequest
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.put(topicId, id, permissions)
	return permissions, nil, http.StatusOK
}

// put stores an entry. The caller holds the lock.
func (p *permissionsStub) put(topicId string, id string, permissions permV2.ResourcePermissions) {
	if p.resources[topicId] == nil {
		p.resources[topicId] = map[string]permV2.ResourcePermissions{}
	}
	p.resources[topicId][id] = permissions
}

// own registers a resource of userId, as creating it through the service would.
func (p *permissionsStub) own(topicId string, id string, userId string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.put(topicId, id, ownerPermissions(userId))
}

// share gives userId exactly the named permissions on an existing resource.
func (p *permissionsStub) share(topicId string, id string, userId string, rights permV2.PermissionsMap) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.resources[topicId][id]
	if !ok {
		entry = permV2.ResourcePermissions{UserPermissions: map[string]permV2.PermissionsMap{}}
	}
	entry.UserPermissions[userId] = rights
	p.put(topicId, id, entry)
}

func (p *permissionsStub) GetResource(_ string, topicId string, id string) (permV2.Resource, error, int) {
	if p.failErr != nil {
		return permV2.Resource{}, p.failErr, p.failCode
	}
	if p.getErr != nil {
		return permV2.Resource{}, p.getErr, p.getCode
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.resources[topicId][id]
	if !ok && !p.appearing[id] {
		return permV2.Resource{}, errors.New("resource does not exist"), http.StatusNotFound
	}
	return permV2.Resource{Id: id, TopicId: topicId, ResourcePermissions: entry}, nil, http.StatusOK
}

func (p *permissionsStub) RemoveResource(_ string, topicId string, id string) (error, int) {
	if p.failErr != nil {
		return p.failErr, p.failCode
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.resources[topicId], id)
	p.removed = append(p.removed, topicId+"/"+id)
	return nil, http.StatusNoContent
}

func (p *permissionsStub) CheckPermission(token string, topicId string, id string, permissions ...permV2.Permission) (bool, error, int) {
	if p.failErr != nil {
		return false, p.failErr, p.failCode
	}
	return p.grants(topicId, id, token, permissions), nil, http.StatusOK
}

func (p *permissionsStub) CheckMultiplePermissionsContext(_ context.Context, token string, topicId string, ids []string, permissions ...permV2.Permission) (map[string]bool, error, int) {
	if p.failErr != nil {
		return nil, p.failErr, p.failCode
	}
	if p.multiCheckErr != nil {
		return nil, p.multiCheckErr, http.StatusServiceUnavailable
	}
	access := map[string]bool{}
	for _, id := range ids {
		access[id] = p.grants(topicId, id, token, permissions)
	}
	return access, nil, http.StatusOK
}

func (p *permissionsStub) ListAccessibleResourceIdsContext(_ context.Context, token string, topicId string, _ permV2.ListOptions, permissions ...permV2.Permission) ([]string, error, int) {
	if p.failErr != nil {
		return nil, p.failErr, p.failCode
	}
	if p.listErr != nil {
		return nil, p.listErr, http.StatusServiceUnavailable
	}
	ids := []string{}
	for _, id := range p.idsOf(topicId) {
		if p.grants(topicId, id, token, permissions) {
			ids = append(ids, id)
		}
	}
	return ids, nil, http.StatusOK
}

func (p *permissionsStub) AdminListResourceIds(_ string, topicId string, _ permV2.ListOptions) ([]string, error, int) {
	if p.failErr != nil {
		return nil, p.failErr, p.failCode
	}
	return p.idsOf(topicId), nil, http.StatusOK
}

// idsOf is the ids of a topic, sorted so a listing does not change between runs.
func (p *permissionsStub) idsOf(topicId string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(p.resources[topicId]))
	for id := range p.resources[topicId] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (p *permissionsStub) grants(topicId string, id string, token string, permissions []permV2.Permission) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.resources[topicId][id]
	if !ok {
		return false
	}
	claims, err := jwt.Parse(token)
	if err != nil {
		return false
	}
	rights, ok := entry.UserPermissions[claims.GetUserId()]
	if !ok {
		return false
	}
	for _, permission := range permissions {
		if !holdsPermission(rights, permission) {
			return false
		}
	}
	return len(permissions) > 0
}

func holdsPermission(rights permV2.PermissionsMap, permission permV2.Permission) bool {
	switch permission {
	case permV2.Read:
		return rights.Read
	case permV2.Write:
		return rights.Write
	case permV2.Execute:
		return rights.Execute
	case permV2.Administrate:
		return rights.Administrate
	}
	return false
}
