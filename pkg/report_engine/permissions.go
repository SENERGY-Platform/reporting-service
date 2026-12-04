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
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/lib"
)

const (
	// TemplatesTopic and ReportsTopic are the permissions-v2 topics this service owns.
	TemplatesTopic = "report-templates"
	ReportsTopic   = "reports"

	// permissionBatchSize keeps the ids below the url length permissions-v2 accepts,
	// which sends them as one comma separated query parameter.
	permissionBatchSize = 100

	// permissionsTimeout bounds one call to permissions-v2. The service methods take
	// no context of their own, so every call carries this one, and boundedPermissions
	// enforces it because the client library ignores the context it is given.
	permissionsTimeout = 10 * time.Second
)

// Permissions is the part of the permissions-v2 client this service uses.
// *permV2.ClientImpl satisfies it.
type Permissions interface {
	GetTopic(token string, id string) (result permV2.Topic, err error, code int)
	SetTopic(token string, topic permV2.Topic) (result permV2.Topic, err error, code int)
	SetPermission(token string, topicId string, id string, permissions permV2.ResourcePermissions) (result permV2.ResourcePermissions, err error, code int)
	GetResource(token string, topicId string, id string) (result permV2.Resource, err error, code int)
	RemoveResource(token string, topicId string, id string) (err error, code int)
	CheckPermission(token string, topicId string, id string, permissions ...permV2.Permission) (access bool, err error, code int)
	CheckMultiplePermissionsContext(ctx context.Context, token string, topicId string, ids []string, permissions ...permV2.Permission) (access map[string]bool, err error, code int)
	ListAccessibleResourceIdsContext(ctx context.Context, token string, topicId string, options permV2.ListOptions, permissions ...permV2.Permission) (ids []string, err error, code int)
	AdminListResourceIds(token string, topicId string, options permV2.ListOptions) (ids []string, err error, code int)
}

var _ Permissions = &permV2.ClientImpl{}
var _ Permissions = &boundedPermissions{}

// errPermissionsTimeout means permissions-v2 did not answer within permissionsTimeout.
// Like every other failure of a check it ends in a refusal and never in a grant.
var errPermissionsTimeout = errors.New("permissions-v2 did not answer in time")

// boundedPermissions gives every call to permissions-v2 a deadline. The client library
// builds its http.Request without a context and hands it to http.DefaultClient, which
// has no timeout, so a context passed to one of its ...Context methods does not limit
// the call: a peer that accepts the connection and then stays silent would block the
// caller forever.
//
// What this does not do: the http request itself runs on and the goroutine ends only
// with it. Bounded is the caller, not the connection.
type boundedPermissions struct {
	inner   Permissions
	timeout time.Duration
}

// newBoundedPermissions wraps permissions unless there are none, because a nil
// Permissions is what tells the service it may decide nothing at all.
func newBoundedPermissions(permissions Permissions, timeout time.Duration) Permissions {
	if permissions == nil {
		return nil
	}
	return &boundedPermissions{inner: permissions, timeout: timeout}
}

// bounded runs call and gives up on it after timeout. The channel is buffered, so the
// goroutine of a call that answers too late is not left blocked on the send.
func bounded[T any](timeout time.Duration, call func() (T, error, int)) (T, error, int) {
	type outcome struct {
		value T
		err   error
		code  int
	}
	done := make(chan outcome, 1)
	go func() {
		value, err, code := call()
		done <- outcome{value: value, err: err, code: code}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-done:
		return result.value, result.err, result.code
	case <-timer.C:
		var zero T
		return zero, errPermissionsTimeout, http.StatusGatewayTimeout
	}
}

func (b *boundedPermissions) GetTopic(token string, id string) (permV2.Topic, error, int) {
	return bounded(b.timeout, func() (permV2.Topic, error, int) {
		return b.inner.GetTopic(token, id)
	})
}

func (b *boundedPermissions) SetTopic(token string, topic permV2.Topic) (permV2.Topic, error, int) {
	return bounded(b.timeout, func() (permV2.Topic, error, int) {
		return b.inner.SetTopic(token, topic)
	})
}

func (b *boundedPermissions) SetPermission(token string, topicId string, id string, permissions permV2.ResourcePermissions) (permV2.ResourcePermissions, error, int) {
	return bounded(b.timeout, func() (permV2.ResourcePermissions, error, int) {
		return b.inner.SetPermission(token, topicId, id, permissions)
	})
}

func (b *boundedPermissions) GetResource(token string, topicId string, id string) (permV2.Resource, error, int) {
	return bounded(b.timeout, func() (permV2.Resource, error, int) {
		return b.inner.GetResource(token, topicId, id)
	})
}

func (b *boundedPermissions) RemoveResource(token string, topicId string, id string) (error, int) {
	_, err, code := bounded(b.timeout, func() (struct{}, error, int) {
		err, code := b.inner.RemoveResource(token, topicId, id)
		return struct{}{}, err, code
	})
	return err, code
}

func (b *boundedPermissions) CheckPermission(token string, topicId string, id string, permissions ...permV2.Permission) (bool, error, int) {
	return bounded(b.timeout, func() (bool, error, int) {
		return b.inner.CheckPermission(token, topicId, id, permissions...)
	})
}

func (b *boundedPermissions) CheckMultiplePermissionsContext(ctx context.Context, token string, topicId string, ids []string, permissions ...permV2.Permission) (map[string]bool, error, int) {
	return bounded(b.timeout, func() (map[string]bool, error, int) {
		return b.inner.CheckMultiplePermissionsContext(ctx, token, topicId, ids, permissions...)
	})
}

func (b *boundedPermissions) ListAccessibleResourceIdsContext(ctx context.Context, token string, topicId string, options permV2.ListOptions, permissions ...permV2.Permission) ([]string, error, int) {
	return bounded(b.timeout, func() ([]string, error, int) {
		return b.inner.ListAccessibleResourceIdsContext(ctx, token, topicId, options, permissions...)
	})
}

func (b *boundedPermissions) AdminListResourceIds(token string, topicId string, options permV2.ListOptions) ([]string, error, int) {
	return bounded(b.timeout, func() ([]string, error, int) {
		return b.inner.AdminListResourceIds(token, topicId, options)
	})
}

// errNoPermissions means the service was built without a permissions client. Nothing
// may be read or written then, because the service is the only instance that separates
// one author's templates and reports from another's.
var errNoPermissions = errors.New("permissions-v2 is not configured")

func permissionsCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), permissionsTimeout)
}

// EnsurePermissionTopics registers the topics this service owns, and only those that
// are missing. Without them nothing can be checked or shared, so the caller has to stop
// the start when this fails. permissions-v2 stores a topic as it is given, so writing a
// bare one over an existing topic would drop its kafka topic and default permissions.
func (r *Client) EnsurePermissionTopics() error {
	if r.Permissions == nil {
		return errNoPermissions
	}
	for _, topic := range []string{TemplatesTopic, ReportsTopic} {
		_, err, code := r.Permissions.GetTopic(permV2.InternalAdminToken, topic)
		if err == nil {
			continue
		}
		if code != http.StatusNotFound {
			return fmt.Errorf("could not read the permissions topic %s (status %v): %w", topic, code, err)
		}
		if _, err, code = r.Permissions.SetTopic(permV2.InternalAdminToken, permV2.Topic{Id: topic}); err != nil {
			return fmt.Errorf("could not register the permissions topic %s (status %v): %w", topic, code, err)
		}
	}
	return nil
}

// ownerPermissions is what the creator of a resource gets. permissions-v2 refuses a
// resource without a user who may administrate it.
func ownerPermissions(userId string) permV2.ResourcePermissions {
	return permV2.ResourcePermissions{
		UserPermissions:  map[string]permV2.PermissionsMap{userId: {Read: true, Write: true, Execute: true, Administrate: true}},
		GroupPermissions: map[string]permV2.PermissionsMap{},
		RolePermissions:  map[string]permV2.PermissionsMap{},
	}
}

// permissionError keeps a token permissions-v2 rejected a matter for the caller and
// turns everything else into a failure of this service.
func permissionError(what string, err error, code int) error {
	if code == http.StatusUnauthorized {
		return fmt.Errorf("%w: %v", lib.ErrUnauthorized, err)
	}
	return fmt.Errorf("could not %s (status %v): %w", what, code, err)
}

// checkPermission answers whether the caller holds the permission on the resource. A
// check that could not be made is an error and never a grant.
func (r *Client) checkPermission(topic string, id string, permission permV2.Permission, authString string) error {
	allowed, err := r.hasPermission(topic, id, permission, authString)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: %s %s", lib.ErrAccessDenied, topic, id)
	}
	return nil
}

func (r *Client) hasPermission(topic string, id string, permission permV2.Permission, authString string) (bool, error) {
	if r.Permissions == nil {
		return false, errNoPermissions
	}
	if id == "" {
		return false, fmt.Errorf("%w: %s without an id", lib.ErrAccessDenied, topic)
	}
	allowed, err, code := r.Permissions.CheckPermission(authString, topic, id, permission)
	if err != nil {
		return false, permissionError("check the permissions of "+topic+" "+id, err, code)
	}
	return allowed, nil
}

// accessibleIds are the ids of a topic the caller holds the permission on. The result
// is a set, so a caller who may read nothing is told apart from a failed lookup by the
// error alone and never by an empty answer.
func (r *Client) accessibleIds(topic string, permission permV2.Permission, authString string) (map[string]bool, error) {
	ids, err := r.accessibleIdList(topic, permission, authString)
	if err != nil {
		return nil, err
	}
	accessible := make(map[string]bool, len(ids))
	for _, id := range ids {
		accessible[id] = true
	}
	return accessible, nil
}

// accessibleIdList is accessibleIds as a list, never nil, for a database filter.
func (r *Client) accessibleIdList(topic string, permission permV2.Permission, authString string) ([]string, error) {
	if r.Permissions == nil {
		return nil, errNoPermissions
	}
	ctx, cancel := permissionsCtx()
	defer cancel()
	// A ListOptions without a limit is unlimited in permissions-v2, so there is
	// nothing to page through here.
	ids, err, code := r.Permissions.ListAccessibleResourceIdsContext(ctx, authString, topic, permV2.ListOptions{}, permission)
	if err != nil {
		return nil, permissionError("list the accessible "+topic, err, code)
	}
	accessible := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			accessible = append(accessible, id)
		}
	}
	return accessible, nil
}

// permittedAmong answers for each of the given ids whether the caller holds the
// permission. An id missing from the answer counts as denied, and an error in any
// batch fails the whole lookup: a partial answer would look like a complete one.
func (r *Client) permittedAmong(topic string, ids []string, permission permV2.Permission, authString string) (map[string]bool, error) {
	if r.Permissions == nil {
		return nil, errNoPermissions
	}
	allowed := make(map[string]bool, len(ids))
	for batch := range slices.Chunk(ids, permissionBatchSize) {
		ctx, cancel := permissionsCtx()
		access, err, code := r.Permissions.CheckMultiplePermissionsContext(ctx, authString, topic, batch, permission)
		cancel()
		if err != nil {
			return nil, permissionError("check the permissions of "+topic, err, code)
		}
		for _, id := range batch {
			allowed[id] = access[id]
		}
	}
	return allowed, nil
}
