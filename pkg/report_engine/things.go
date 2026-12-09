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

// thingData resolves a thingQuery with the token of the run. Only things of kind meter
// are returned.
func (r *Client) thingData(authToken string, query lib.ThingQuery) (lib.ThingResult, error) {
	if r.DeviceRepository == nil {
		return lib.ThingResult{}, errors.New("thingQuery needs the device repository")
	}
	things, err := r.DeviceRepository.ListThings(authToken, device_repository.ThingKindMeter)
	if err != nil {
		return lib.ThingResult{}, fmt.Errorf("reading the things from the device repository: %w", err)
	}
	return lib.ThingResult{Things: things}, nil
}
