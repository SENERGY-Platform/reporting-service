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
	"net/http"
	"slices"
	"testing"
	"time"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
)

// blockingPermissions answers no call until release is closed, the way a peer that
// accepts the connection and then stays silent does. Every other method is nil and
// would panic, which is what makes an unexpected call visible.
type blockingPermissions struct {
	Permissions
	release chan struct{}
}

func (p *blockingPermissions) CheckPermission(string, string, string, ...permV2.Permission) (bool, error, int) {
	<-p.release
	return true, nil, http.StatusOK
}

// The client library builds its request without a context and hands it to a http
// client without a timeout, so the context of its ...Context methods does not bound
// the call. Without the decorator a silent permissions-v2 would hold every listing
// and every report job forever.
func TestACheckThatNeverAnswersIsGivenUpOnAndRefused(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	client := &Client{Permissions: newBoundedPermissions(&blockingPermissions{release: release}, 50*time.Millisecond)}

	done := make(chan error, 1)
	go func() {
		done <- client.checkPermission(ReportsTopic, "r1", permV2.Read, userToken("u1"))
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the call came back without an error: a check that was never made must not be a grant")
		}
		if !errors.Is(err, errPermissionsTimeout) {
			t.Errorf("err = %v, want the permissions timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not come back, the deadline did not bound it")
	}
}

// Writing a bare topic over an existing one drops its kafka topic and its default
// permissions, so a restart must leave a topic that is already there alone.
func TestEnsurePermissionTopicsWritesOnlyTheMissingTopics(t *testing.T) {
	cases := map[string]struct {
		existing []string
		want     []string
	}{
		"both there":         {existing: []string{TemplatesTopic, ReportsTopic}, want: nil},
		"none there":         {existing: nil, want: []string{TemplatesTopic, ReportsTopic}},
		"only reports there": {existing: []string{ReportsTopic}, want: []string{TemplatesTopic}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			permissions := newPermissionsStub()
			for _, topic := range tc.existing {
				permissions.existingTopics[topic] = true
			}
			client := &Client{Permissions: permissions}

			if err := client.EnsurePermissionTopics(); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(permissions.topics, tc.want) {
				t.Errorf("wrote %v, want %v", permissions.topics, tc.want)
			}
		})
	}
}

// failingTopicLookup cannot answer what a topic looks like, while writing one would
// succeed. Writing anyway would replace a live topic with a bare one.
type failingTopicLookup struct {
	Permissions
	written []string
}

func (p *failingTopicLookup) GetTopic(string, string) (permV2.Topic, error, int) {
	return permV2.Topic{}, errors.New("permissions-v2 is down"), http.StatusServiceUnavailable
}

func (p *failingTopicLookup) SetTopic(_ string, topic permV2.Topic) (permV2.Topic, error, int) {
	p.written = append(p.written, topic.Id)
	return topic, nil, http.StatusOK
}

// A lookup that fails for another reason than a missing topic says nothing about the
// topic, so the start is stopped rather than the topic overwritten.
func TestEnsurePermissionTopicsStopsWhenTheTopicCannotBeRead(t *testing.T) {
	permissions := &failingTopicLookup{}
	client := &Client{Permissions: permissions}

	err := client.EnsurePermissionTopics()

	if err == nil {
		t.Fatal("expected the start to be stopped")
	}
	if len(permissions.written) != 0 {
		t.Errorf("wrote %v, want nothing written over a topic that could not be read", permissions.written)
	}
}
