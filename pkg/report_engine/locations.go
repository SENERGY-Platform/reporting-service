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

	"github.com/SENERGY-Platform/reporting-service/lib"
	"github.com/SENERGY-Platform/reporting-service/pkg/apis/device_repository"
)

// locationData resolves a locationQuery with the token of the run.
func (r *Client) locationData(authToken string, query lib.LocationQuery) (lib.LocationResult, error) {
	if r.DeviceRepository == nil {
		return lib.LocationResult{}, errors.New("locationQuery needs the device repository")
	}
	locations, err := r.DeviceRepository.ListLocations(authToken)
	if err != nil {
		return lib.LocationResult{}, fmt.Errorf("reading the locations from the device repository: %w", err)
	}
	return buildLocationResult(locations, query.WithImage == nil || *query.WithImage), nil
}

// buildLocationResult drops the image after reading when withImage is false, because
// the api cannot leave it out.
func buildLocationResult(locations []device_repository.Location, withImage bool) lib.LocationResult {
	result := lib.LocationResult{
		Locations:        make([]lib.LocationEntry, 0, len(locations)),
		LocationByDevice: map[string]lib.LocationRef{},
	}
	for _, location := range locations {
		entry := lib.LocationEntry{
			Id:             location.Id,
			Name:           location.Name,
			Description:    location.Description,
			Image:          location.Image,
			DeviceIds:      nonNil(location.DeviceIds),
			DeviceGroupIds: nonNil(location.DeviceGroupIds),
		}
		if !withImage {
			entry.Image = ""
		}
		result.Locations = append(result.Locations, entry)
		for _, deviceId := range location.DeviceIds {
			// A device in several locations belongs to the first in api order, so two runs agree.
			if _, taken := result.LocationByDevice[deviceId]; !taken {
				result.LocationByDevice[deviceId] = lib.LocationRef{Id: location.Id, Name: location.Name}
			}
		}
	}
	return result
}

func nonNil(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
