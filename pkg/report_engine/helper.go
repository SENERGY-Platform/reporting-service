/*
 * Copyright 2025 InfAI (CC SES)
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
	"strconv"
	"strings"
	"time"

	snrgyModels "github.com/SENERGY-Platform/models/go/models"
	"github.com/SENERGY-Platform/reporting-service/lib"
)

// attachmentNameMaxLength keeps the name short enough that a mail client still shows it whole.
const attachmentNameMaxLength = 60

// umlauts are spelled out rather than dropped, a "Wrmebericht" reads worse than a longer name.
var umlauts = strings.NewReplacer(
	"ä", "ae", "ö", "oe", "ü", "ue",
	"Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss",
)

func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("empty duration string")
	}

	var total time.Duration
	var numStr string
	var num int64
	var err error

	for i := 0; i < len(s); {
		// Find the next number
		start := i
		for i < len(s) && (s[i] == '-' || s[i] == '+' || s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
			i++
		}
		if i == start {
			return 0, errors.New("invalid duration: " + s)
		}
		numStr = s[start:i]

		// Parse the number
		num, err = strconv.ParseInt(numStr, 10, 64)
		if err != nil {
			return 0, err
		}

		// Get the unit
		if i >= len(s) {
			return 0, errors.New("missing unit in duration: " + s)
		}
		unit := s[i]
		i++

		// Convert to time.Duration
		var d time.Duration
		switch unit {
		case 's':
			d = time.Duration(num) * time.Second
		case 'm':
			d = time.Duration(num) * time.Minute
		case 'h':
			d = time.Duration(num) * time.Hour
		case 'd':
			d = time.Duration(num) * 24 * time.Hour
		case 'w':
			d = time.Duration(num) * 7 * 24 * time.Hour
		default:
			return 0, errors.New("unknown unit " + string(unit) + " in duration " + s)
		}

		// ParseInt already applied the sign, so subtracting a negative value here
		// would flip it back to positive.
		total += d
	}

	return total, nil
}

func hasAttributeWithKey(attributes []snrgyModels.Attribute, key string) bool {
	for _, attr := range attributes {
		if attr.Key == key {
			return true
		}
	}
	return false
}

// AttachmentName is what the recipient of a report sees in their mail. The engine's file id,
// which the attachment used to carry, says nothing about the report and sorts by chance in a
// folder, so the report's own name and the day of the run take its place.
func AttachmentName(reportName string, extension string, at time.Time) string {
	// The day the recipient is living in, not the server's. A run shortly after midnight would
	// otherwise date the report to the day before, in the zone the figures already use.
	if loc, err := time.LoadLocation(lib.DefaultTimeZone); err == nil {
		at = at.In(loc)
	}
	name := fileNameOf(reportName)
	if name == "" {
		name = "report"
	}
	return name + "_" + at.Format("2006-01-02") + "." + extension
}

// fileNameOf cuts a report name down to the characters mail clients, Windows and the shell all
// carry. Everything else becomes a single dash, so a name stays one word per word.
func fileNameOf(name string) string {
	var b strings.Builder
	last := rune(0)
	for _, r := range umlauts.Replace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
			last = r
		case last != '-':
			b.WriteRune('-')
			last = '-'
		}
	}
	// Every rune left is ASCII, so the cut cannot land inside a character.
	out := strings.Trim(b.String(), "-_")
	if len(out) > attachmentNameMaxLength {
		out = strings.Trim(out[:attachmentNameMaxLength], "-_")
	}
	return out
}
