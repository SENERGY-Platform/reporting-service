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

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"sync"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
)

// permissionsStub answers a check of these handler tests with yes for a resource that
// has an entry and is not in denied. An id without an entry is refused, because the
// real client refuses it too and a stub that granted it would let these tests claim
// answers the service never gives. What the permissions themselves decide is covered
// where that logic lives, in the report engine.
type permissionsStub struct {
	mu sync.Mutex
	// ids is topic -> resource ids that have an entry.
	ids map[string][]string
	// denied is topic+"/"+id for a resource the caller holds nothing on.
	denied  map[string]bool
	removed []string
}

func newPermissionsStub() *permissionsStub {
	return &permissionsStub{ids: map[string][]string{}, denied: map[string]bool{}}
}

func (p *permissionsStub) deny(topicId string, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.denied[topicId+"/"+id] = true
}

// grant gives a resource an entry, as creating it through the service would.
func (p *permissionsStub) grant(topicId string, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids[topicId] = append(p.ids[topicId], id)
}

func (p *permissionsStub) allows(topicId string, id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.denied[topicId+"/"+id] {
		return false
	}
	return slices.Contains(p.ids[topicId], id)
}

func (p *permissionsStub) GetTopic(_ string, id string) (permV2.Topic, error, int) {
	return permV2.Topic{Id: id}, nil, http.StatusOK
}

func (p *permissionsStub) SetTopic(_ string, topic permV2.Topic) (permV2.Topic, error, int) {
	return topic, nil, http.StatusOK
}

func (p *permissionsStub) SetPermission(_ string, topicId string, id string, permissions permV2.ResourcePermissions) (permV2.ResourcePermissions, error, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids[topicId] = append(p.ids[topicId], id)
	return permissions, nil, http.StatusOK
}

func (p *permissionsStub) GetResource(_ string, topicId string, id string) (permV2.Resource, error, int) {
	if !slices.Contains(p.known(topicId), id) {
		return permV2.Resource{}, errors.New("resource does not exist"), http.StatusNotFound
	}
	return permV2.Resource{Id: id, TopicId: topicId}, nil, http.StatusOK
}

func (p *permissionsStub) RemoveResource(_ string, topicId string, id string) (error, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removed = append(p.removed, topicId+"/"+id)
	kept := make([]string, 0, len(p.ids[topicId]))
	for _, known := range p.ids[topicId] {
		if known != id {
			kept = append(kept, known)
		}
	}
	p.ids[topicId] = kept
	return nil, http.StatusNoContent
}

func (p *permissionsStub) CheckPermission(_ string, topicId string, id string, _ ...permV2.Permission) (bool, error, int) {
	return p.allows(topicId, id), nil, http.StatusOK
}

func (p *permissionsStub) CheckMultiplePermissionsContext(_ context.Context, _ string, topicId string, ids []string, _ ...permV2.Permission) (map[string]bool, error, int) {
	access := map[string]bool{}
	for _, id := range ids {
		access[id] = p.allows(topicId, id)
	}
	return access, nil, http.StatusOK
}

func (p *permissionsStub) ListAccessibleResourceIdsContext(_ context.Context, _ string, topicId string, _ permV2.ListOptions, _ ...permV2.Permission) ([]string, error, int) {
	accessible := []string{}
	for _, id := range p.known(topicId) {
		if p.allows(topicId, id) {
			accessible = append(accessible, id)
		}
	}
	return accessible, nil, http.StatusOK
}

func (p *permissionsStub) AdminListResourceIds(_ string, topicId string, _ permV2.ListOptions) ([]string, error, int) {
	return p.known(topicId), nil, http.StatusOK
}

func (p *permissionsStub) known(topicId string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := append([]string(nil), p.ids[topicId]...)
	sort.Strings(ids)
	return ids
}
