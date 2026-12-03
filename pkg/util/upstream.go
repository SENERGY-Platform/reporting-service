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

package util

import "strings"

// MaxUpstreamBodyRunes bounds how much of a foreign answer may travel with an error.
const MaxUpstreamBodyRunes = 300

// ShortUpstreamBody puts a foreign answer on one line and cuts it. An error from here reaches a
// log at ERROR level, which notifies, and the stored error of a report job, which the owner
// reads, so an unbounded body would put a kilobyte of someone else's HTML in both.
func ShortUpstreamBody(body string) string {
	line := strings.Join(strings.Fields(body), " ")
	if runes := []rune(line); len(runes) > MaxUpstreamBodyRunes {
		return string(runes[:MaxUpstreamBodyRunes]) + "..."
	}
	return line
}
