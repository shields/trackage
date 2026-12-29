<!--
Copyright © 2026 Michael Shields

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# USPS Informed Visibility (IV-MTR) API — research report

Scope: the pull REST API of USPS Informed Visibility Mail Tracking & Reporting
(IV-MTR), and of that only the login and the lookup of one piece by Intelligent
Mail barcode (IMb). Containers, trays, the lookup by Mailer ID and serial
number, and Business Reply Mail are left out.

Facts come from the USPS documents listed under [Sources](#sources), read on
2026-12-26, unless another source is named. **Only the time zone of scans (§8)
has been checked against the live service**; §14 lists what else such a check
has to settle.

---

## 1. Authentication

The account is a USPS Business Customer Gateway (BCG) account with the IV-MTR
service at the "BSA or BSA Delegate Access Level" (Toolkit §2). There is no API
key and no application registration.

`POST https://services.usps.com/oauth/authenticate` with
`Content-Type: application/json` (Toolkit §3.1):

```json
{
  "username": "IVuser",
  "password": "password",
  "grant_type": "authorization",
  "response_type": "token",
  "scope": "user.info.ereg,iv1.apis",
  "client_id": "687b8a36-db61-42f7-83f7-11c79bf7785e"
}
```

`scope` and `client_id` are the same for every user: "only replace the username
and password with your BCG credentials".

```json
{
  "token_type": "Bearer",
  "access_token": "abcd==",
  "expires_in": 900,
  "refresh_token": "wxyz=="
}
```

- Lookups carry `Authorization: Bearer <access_token>`. The token lasts 15
  minutes.
- `POST https://services.usps.com/oauth/token` exchanges the refresh token for a
  new access token. The refresh token's lifetime is **not documented**, and the
  sample reply has no new one. trackage logs in again instead.
- The replies to a failed login are **not documented**.
- "Connectivity details should be configurable (not hard-coded) as connectivity
  may change." (Toolkit §3)
- "The IV-MTR API only supports TLS 1.2" (Toolkit §3, 2023).
- The release notes list login maintenance on 2026-08-29 ("login authentication
  modernization") and 2026-09-02, without any change to URLs, fields, or tokens.
  The toolkit predates both.

---

## 2. Carrier list

USPS only. The API has no carrier parameter.

---

## 3. Carrier identification

None needed. An IMb is 20 digits (barcode ID, service type, Mailer ID, and
serial number) followed by a routing ZIP Code of 0, 5, 9, or 11 digits, so 20,
25, 29, or 31 in all. The toolkit states no length for the lookup; its samples
have 31.

"The single piece IMb query requires a full IMb" (FAQ Q3). The author of the
[mailwatch](https://github.com/ak2k/mailwatch/blob/da245b0ce52344be823386ff246e85dff55ab12f/)
client reports from live use that the API matches only the whole printed
barcode, routing code included.

---

## 4. Register / create a tracking subscription

None. USPS records scans of every barcoded piece.

---

## 5. Get tracking status

`GET https://iv.usps.com/ivws_api/informedvisapi/api/mt/get/piece/imb/{imb}`

Every reply has two fields: "For successful requests, the message will be null
and data will contain the response. For failed requests, data will be null, and
message will contain an error message." (Toolkit §3.4)

Sample from Toolkit §4.1.1.1:

```json
{
  "message": null,
  "data": {
    "piece_id": "905d42f9-8920-11e8-8611-5553abcdfa9c",
    "mail_class": "First-Class Reply",
    "start_the_clock_facility_city": "SAN ANTONIO",
    "start_the_clock_facility_zip": "78284",
    "mail_shape": "Letter",
    "expected_delivery_date": "2018-06-04",
    "start_the_clock_facility_state": "TX",
    "edoc_submitter_crid": "20490640",
    "anticipated_delivery_date": "2018-06-04",
    "edoc_job_id": null,
    "parent_container_edoc_imcb": ["830812411106377277681234"],
    "scans": [
      {
        "scan_date_time": "2018-06-06T11:44:32",
        "scanner_type": "MPE",
        "scan_facility_zip": "90052",
        "mail_phase": "Phase 2 - Destination Processing",
        "device_id": "DBCS-057",
        "scan_facility_locale_key": "Z24121",
        "scan_event_code": "898",
        "handling_event_type": "A",
        "scan_facility_state": "CA",
        "scan_facility_name": "LOS ANGELES",
        "scan_facility_city": "LOS ANGELES"
      }
    ],
    "start_the_clock_facility_locale_key": "W26439",
    "parent_tray_edoc_imct": ["830812411106377277681234"],
    "start_the_clock_facility_name": "SAN ANTONIO",
    "start_the_clock_date": "2018-06-01",
    "imb": "0024310753219160736237660321839"
  }
}
```

Only `imb`, `piece_id`, `mail_class`, and `mail_shape` are always present;
`scans` is optional. The field table has `machine_name` where the sample has
`device_id`.

The two delivery dates (Data Dictionary):

- `anticipated_delivery_date` is the date the piece "will be out for delivery",
  calculated once it has "a finalized scan". trackage prefers this one.
- `expected_delivery_date` comes from "the published origin entry and
  destination entry service standards" and does not change.

---

## 6. Status

There is no status field. trackage derives one from the operation codes in §7:

| Scans                            | trackage status |
| -------------------------------- | --------------- |
| Any return-to-sender code        | `exception`     |
| Otherwise, code 517              | `delivered`     |
| Otherwise, any scan              | `in_transit`    |
| Data for the piece, but no scans | `pending`       |
| No data for the piece (see §13)  | `unknown`       |

---

## 7. Operation codes

`scan_event_code` is a "three-digit Scan Event Code, or operation code" (User
Guide §15.3), a string that the Operation Codes List v11.3 defines.

**Delivery**: only 517, "Logical delivery event, which is an implied event
created by IV-MTR, indicating when the mailpiece should have been delivered". It
is generated when the carrier's device leaves the area of the address on the
anticipated delivery date, or at the equivalent moment for a PO Box or caller
service (User Guide §E.3.2). No code records a physical delivery scan of a
letter or flat. "Assumed and logical events require eDoc" (FAQ Q4), so mail
submitted without electronic documentation never gets a 517.

**Return to sender**: every active code whose name or description says RTS and
does not also cover forwarding.

| Code | Name                                 | Mail    |
| ---- | ------------------------------------ | ------- |
| 059  | CIOSS (PARS) RTS LIFT/LABEL          | Letters |
| 086  | CIOSS Auto Labeling PARS RTS Rejects | Letters |
| 091  | CIOSS (PARS) RTS IMAGE LIFT          | Letters |
| 096  | CIOSS (PARS) OTHER MODE              | Letters |
| 099  | CIOSS (PARS) RTS LABEL MODE          | Letters |
| 501  | AI FPARS FLATS RTS IMAGE LIFT        | Flats   |
| 506  | AI FPARS RTS OTHER                   | Flats   |
| 509  | AI FPARS FLATS RTS LABEL             | Flats   |
| 801  | FPARS FLATS RTS IMAGE LIFT           | Flats   |
| 806  | FPARS RTS OTHER                      | Flats   |
| 809  | FPARS FLATS RTS LABEL                | Flats   |

Codes that trackage keeps as `in_transit`:

- Forwarding: 052, 058, 092, 093, 097, 098, 503, 508, 803, 808.
- Forwarding or return, without saying which: 094, 095, 499, 505, 797, 805.
- Retired return-to-sender codes: 047 and 469.
- Customs or Postal Inspection Service hold: 103 and 104, "Scanning used to
  identify targeted hold items". The list does not say how a hold ends, and no
  code marks a release. A
  [customs broker](https://jfschb.com/services/postal-formal-entry/) says of a
  parcel held by customs that "most of the time it will move on its own", but
  that one whose addressee gets a notice goes back to the sender if nobody
  answers it. No source found covers letters and flats.

---

## 8. Tracking events / history

`scans[]` has no documented order.

| Field                                                                                  | Notes                                                                                            |
| -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| `scan_date_time`                                                                       | `2018-06-06T11:44:32`. No UTC offset; in the facility's time zone, see below                     |
| `scan_event_code`                                                                      | See §7. A string, but `null` in one container sample                                             |
| `mail_phase`                                                                           | Text such as `Phase 3c - Destination Sequenced Carrier Sortation` or `PARS Processing`           |
| `handling_event_type`                                                                  | `A` actual, `AA` assumed actual, `L` logical, `AL` assumed logical. Some samples spell these out |
| `scan_facility_name`, `scan_facility_city`, `scan_facility_state`, `scan_facility_zip` | Optional. For code 517 the Data Dictionary leaves all but the ZIP empty                          |

The Data Dictionary, which describes the push feeds, says that their scan times
are in the facility's time zone and carry an offset. No document gives the zone
of the API's times, but they are the same readings without the offset. On
2026-12-29 the API and a One-Time Query file from the IV-MTR website had 246
scans of the same 117 pieces in common. Each had the same clock time in both,
and the file added `-0800`. All were at California facilities, so other time
zones are unconfirmed.

The adapter finds the facility's zone from `scan_facility_zip`, with the list of
ZIP Code prefixes in `backend/uspsiv/zones.go`. The list was made on 2026-12-29
from US government data, which is in the public domain:

- A ZIP Code that has a Census ZIP Code Tabulation Area gets the zone, on the
  Department of Transportation's
  [Time Zones](https://www.arcgis.com/home/item.html?id=5cf8b27b6e8d4e809a4414914a09202a)
  map, of the interior point in the Census
  [2026 Gazetteer](https://www2.census.gov/geo/docs/maps-data/data/gazetteer/2026_Gazetteer/).
- In Arizona, only the Navajo Nation observes daylight saving time. A point
  there, and not in the Hopi Reservation, on the Census
  [2024 tribal areas map](https://www2.census.gov/geo/tiger/GENZ2024/shp/) gets
  `America/Denver`, and any other `America/Phoenix`.
- In 16 ZIP Codes, the interior point and the town are in different zones. They
  get the zone of the town by
  [49 CFR part 71](https://www.ecfr.gov/current/title-49/subtitle-A/part-71) or
  the Arizona rule: 37377, 37419, 42603, 42757, 46968, 57521, 57601, 69161,
  83522, 83542, 86003, 86034, 86040, 86047, 86512, and 89883.
- Prefixes 005, 375, 399, and 889 have no Census area. They get the zone of
  their city in USPS
  [labeling list L002](https://fast.usps.com/fast/fastApp/resources/labelListFileDetails.action?listCode=L002).
- These give no zone: overseas military and diplomatic mail; Palau, Micronesia,
  and the Marshall Islands; and 569 and 888, which L002 does not assign.

Any other ZIP Code without a Census area, such as one for PO boxes only, gets
the zone of the longest listed prefix. That can be wrong where neighboring ZIP
Codes are in different zones, as in 373 (Tennessee).

---

## 9. Webhooks

IV-MTR can push data feeds over HTTPS or SFTP. trackage does not use them, since
it accepts no inbound HTTP.

---

## 10. Rate limits and retention

- 500 requests per minute per Customer Registration ID, then HTTP 429 with "Too
  many requests. Please try again later." (Toolkit §3.5). FAQ Q6 says that there
  is no limit on the queries in a day.
- "Data is available for 30 days after the scan date using the API." (FAQ Q7)
- Since 2026-09-12, data goes only to "mailers who own a particular Customer
  Registration ID (CRID) and/or Mailer ID (MID), or who have been delegated
  access to that CRID/MID" (Release Notes).

---

## 11. Pricing

**Not documented** in the sources read.

---

## 12. Error response shape

| Status | Meaning in the toolkit        | trackage error          |
| ------ | ----------------------------- | ----------------------- |
| 403    | "Unauthorized User"           | `ErrAuth`               |
| 404    | "Server could not be reached" | `APIError`, no sentinel |
| 429    | "Too many requests"           | `ErrRateLimited`        |
| 500    | "Internal Server Error"       | `APIError`, no sentinel |

Toolkit §3.4 shows this failure body without its HTTP status:

```json
{
  "data": null,
  "message": "User is not authorized to view data"
}
```

trackage returns `ErrAuth` for it at a 2xx status, 401, or 403. At any other
status the table applies.

---

## 13. Quirks / gotchas

- **An unknown barcode is not an HTTP error.** The toolkit does not describe the
  reply. mailwatch, from live use, documents
  `{"message": "Barcode not found.", "data": null}`, and its code expects
  HTTP 200. trackage also reads an empty body, an empty message, and a message
  with "no results" as no data; no source read here shows USPS sending those.
- **"Barcode not found" can be false.** The Development Tracker (defect
  E-101038) says that users "receive a “Barcode not found” error, even when data
  is present for the IMb", and that this is "a timeout error that returns when a
  request is running long". It lists the defect under "FY27 Completed Releases",
  dated 2025-12-12 and labeled "Testing & Validations", but does not say that it
  is fixed.
- **Business Reply Mail is not served** by this lookup. It has its own endpoint,
  `/api/mt/get/piece/list/imb/{imb}/date/{date}`, whose sample reply in the
  toolkit is not valid JSON.
- **A return may not show.** No document says which barcode a piece carries once
  it is labeled for return, so the lack of a return-to-sender code does not
  prove that the piece went on to the addressee.

---

## 14. To settle against the live service

- Whether the documented login still works after the 2026 maintenance.
- The reply to a wrong password, and the reply to a lookup with an expired
  token. The toolkit lists no 401 for the lookup.
- The status and body for a barcode with no data.
- The status and body for a barcode on a Mailer ID the account has no access to.
- Whether scan times outside the Pacific time zone are also in the facility's
  zone.

---

## Sources

- IV-MTR API Developer Toolkit v2.6.4, 2023, the version that
  <https://postalpro.usps.com/informedvisibility/APItoolkit> links:
  <https://postalpro.usps.com/mnt/glusterfs/2023-05/IV-MTR%20API%20Developer%20Toolkit_v2.6.4.pdf>
- IV-MTR API FAQ v3.0:
  <https://postalpro.usps.com/mnt/glusterfs/2024-05/FAQ_IV-MTR_API_v3.0_0.pdf>
- IV-MTR User Guide v2.19.9:
  <https://postalpro.usps.com/mnt/glusterfs/2026-09/IV_MTR_UserGuide_v2.19.9.pdf>
- IV-MTR Operation Codes List v11.3:
  <https://postalpro.usps.com/mnt/glusterfs/2026-11/IV-MTR_OperationCodesList_v11.3_11302026.xlsx>
- IV-MTR Release Notes through 2027-01-09:
  <https://postalpro.usps.com/mnt/glusterfs/2026-12/IV_MTR_ReleaseNotes_01.09.2027_0.pdf>
- IV-MTR Development Tracker, 2026-12-18:
  <https://postalpro.usps.com/mnt/glusterfs/2026-12/IV-MTR%20Development%20Tracker%20-%2012.18.2026.xlsx>
- IV-MTR External Data Dictionary, 2021-05-07, which describes the push feeds:
  <https://postalpro.usps.com/mnt/glusterfs/2021-05/IV_MTR_External_DataDictionary_20210507.xlsx>
- mailwatch, a third-party client:
  <https://github.com/ak2k/mailwatch/blob/da245b0ce52344be823386ff246e85dff55ab12f/mailwatch/usps_api.py>
