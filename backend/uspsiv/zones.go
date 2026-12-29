// Copyright © 2026 Michael Shields
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package uspsiv

import (
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // The system may have no time zone database.
)

// prefixesByZone lists the ZIP Code prefixes in each time zone. The longest
// prefix of a ZIP Code that is listed decides its zone. The empty zone holds
// prefixes that do not give a US time zone, mostly those of overseas military
// and diplomatic mail.
//
// docs/research/usps-iv.md says how the list was made.
var prefixesByZone = map[string]string{
	"America/New_York": `
		0 005 1 2 3 32456 37341 37343 37381 37385 37391 398 399 4 40142 40175 40177 425 4263 42647 42649
		42653 42701 42716 42718 42724 4273 42740 42748 42757 42758 42776 42784 42788`,
	"America/Chicago": `
		324 325 35 36 370 371 372 37301 37305 37306 37313 37318 37324 37327 37328 37330 37334 37335
		37338 37339 3734 37352 37355 37356 37357 37359 37360 37365 37366 37367 37374 37375 37376 3738
		3739 375 37723 38 39 40111 40115 40119 4014 40152 4017 42 463 464 46531 46532 46534 46968 47514
		47515 47520 47523 47525 47531 47537 47550 47551 47552 47574 47576 47577 47579 47586 47588 476
		477 47922 47943 47948 47951 47963 47964 47977 47978 49801 49802 49812 49815 49821 49831 49834
		49847 49848 49852 49858 49863 49870 49873 49874 49876 49877 49881 49886 49887 49892 49893 49896
		49902 49903 49911 49915 49920 49927 49935 49938 49947 49959 49968 49969 5 57601 57631 57632
		57646 57648 58631 58638 6 69120 69123 69142 69143 69151 69157 7 79830 79832 79834`,
	"America/Denver": `
		57521 57532 57537 57543 57547 57551 57552 57553 57567 57574 57577 576 577 58529 58533 58562
		58564 58569 586 58838 59 67733 67735 67741 67758 67761 67762 67836 67857 67878 67879 69021 69023
		69027 69030 69033 69037 69041 69045 6912 69131 69133 69134 6914 6915 69162 69168 69211 69216
		69218 69219 693 79821 7983 79847 79849 79851 79853 799 8 83547 83549 86016 86020 86031 86033
		86035 86044 86045 86053 86054 865 89883 979`,
	"America/Phoenix":     "85 86 86502 86512",
	"America/Los_Angeles": "835 838 889 89 9 960 961 97904 97905 97907",
	"America/Anchorage":   "995 996 997 998 999",
	"America/Adak":        "99546 99547",
	"Pacific/Honolulu":    "967 968",
	"America/Puerto_Rico": "00",
	"Pacific/Guam":        "9691 9692 9695",
	"Pacific/Pago_Pago":   "96799",
	"":                    "09 340 569 888 96",
}

var zonesByPrefix = sync.OnceValue(func() map[string]*time.Location {
	zones := make(map[string]*time.Location)
	for name, prefixes := range prefixesByZone {
		zone := unknownZone
		if name != "" {
			zone = mustLoadZone(name)
		}
		for prefix := range strings.FieldsSeq(prefixes) {
			zones[prefix] = zone
		}
	}
	return zones
})

func mustLoadZone(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

// zoneOf returns the time zone of a five-digit or longer ZIP Code, or
// unknownZone if the ZIP Code does not determine it.
func zoneOf(zip string) *time.Location {
	if len(zip) >= 5 {
		for n := 5; n > 0; n-- {
			if zone, ok := zonesByPrefix()[zip[:n]]; ok {
				return zone
			}
		}
	}
	return unknownZone
}
