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
	"fmt"
	"net/http"

	permV2 "github.com/SENERGY-Platform/permissions-v2/pkg/client"
	"github.com/SENERGY-Platform/reporting-service/pkg/util"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// reportOwner is what the backfill needs of a stored report.
type reportOwner struct {
	Id     string `bson:"_id"`
	UserId string `bson:"userid"`
}

// BackfillReportPermissions gives every stored report without a permission entry one
// for its owner. It runs at every start and writes nothing for a report that already
// has an entry, so repeating it changes nothing. A report whose entry cannot be written
// is logged and the others go on: one unreachable report must not keep the service down.
func (r *Client) BackfillReportPermissions() error {
	if r.Permissions == nil {
		return errNoPermissions
	}
	known, err, code := r.Permissions.AdminListResourceIds(permV2.InternalAdminToken, ReportsTopic, permV2.ListOptions{})
	if err != nil {
		return permissionError("list the known report permissions", err, code)
	}
	hasEntry := make(map[string]bool, len(known))
	for _, id := range known {
		hasEntry[id] = true
	}
	owners, err := reportOwners()
	if err != nil {
		return err
	}
	written, failed := 0, 0
	for _, owner := range owners {
		if hasEntry[owner.Id] {
			continue
		}
		if owner.UserId == "" {
			// permissions-v2 refuses an entry without a user who may administrate it
			util.Logger.Error("report without an owner, its permissions were not written", "report_id", owner.Id)
			failed++
			continue
		}
		// The listing above is one snapshot. A report shared while the backfill runs
		// gets its entry after it, and writing the bare owner rights over that entry
		// would drop the share without a trace, so the entry is read once more.
		exists, existsErr := r.hasPermissionEntry(owner.Id)
		if existsErr != nil {
			util.Logger.Error("could not read the permissions of a report", "error", existsErr, "report_id", owner.Id)
			failed++
			continue
		}
		if exists {
			continue
		}
		if _, setErr, setCode := r.Permissions.SetPermission(permV2.InternalAdminToken, ReportsTopic, owner.Id, ownerPermissions(owner.UserId)); setErr != nil {
			util.Logger.Error("could not write the permissions of a report", "error", setErr, "code", setCode, "report_id", owner.Id)
			failed++
			continue
		}
		written++
	}
	if written > 0 || failed > 0 {
		util.Logger.Info("backfilled report permissions", "written", written, "failed", failed)
	}
	if failed > 0 {
		return fmt.Errorf("%v of %v reports without permissions did not get an entry", failed, written+failed)
	}
	return nil
}

// hasPermissionEntry answers whether a report already has a permission entry. Only a
// 404 means it has none, every other failure is passed on: an entry that may exist
// must not be written over.
func (r *Client) hasPermissionEntry(id string) (bool, error) {
	_, err, code := r.Permissions.GetResource(permV2.InternalAdminToken, ReportsTopic, id)
	if err == nil {
		return true, nil
	}
	if code == http.StatusNotFound {
		return false, nil
	}
	return false, permissionError("read the permissions of report "+id, err, code)
}

// reportOwners reads id and owner of every stored report. The cursor is drained before
// anything is written, because writing the entries takes longer than a cursor lives.
func reportOwners() (owners []reportOwner, err error) {
	ctx, cancel := dbCtx()
	defer cancel()
	cur, err := Reports().Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"userid": 1}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = cur.Close(ctx) }()
	for cur.Next(ctx) {
		var owner reportOwner
		if err = cur.Decode(&owner); err != nil {
			return nil, err
		}
		owners = append(owners, owner)
	}
	return owners, cur.Err()
}
