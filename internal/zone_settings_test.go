package internal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
)

func TestZoneSettingsFollowPlanAndRoundTrip(t *testing.T) {
	for _, test := range []struct {
		plan     string
		writable bool
	}{{"free", false}, {"pro", true}} {
		t.Run(test.plan, func(t *testing.T) {
			zone := testZoneFixture(zoneKindFull)
			zone.Plan = map[string]string{"legacy_id": test.plan}
			var current bool
			client := &Client{accountID: fixtureAccountID, exchange: func(_ context.Context, request abi.HTTPRequest) (abi.HTTPResponse, error) {
				if len(request.Parts) == 2 {
					assertZoneRequest(t, request, http.MethodGet, "zones", fixtureZoneID)
					return zoneResponse(t, zone), nil
				}
				if request.Method == http.MethodPatch {
					assertZoneRequest(t, request, http.MethodPatch, "zones", fixtureZoneID, "dns_settings")
					var patch map[string]bool
					if err := json.Unmarshal(request.Body, &patch); err != nil || len(patch) != 1 || !patch[flattenCNAMEKey] {
						t.Fatalf("wrong settings patch: %+v, %v", patch, err)
					}
					current = true
				} else {
					assertZoneRequest(t, request, http.MethodGet, "zones", fixtureZoneID, "dns_settings")
				}
				return zoneResponse(t, map[string]bool{flattenCNAMEKey: current}), nil
			}}
			read := func(want bool) {
				t.Helper()
				settings, err := client.GetZoneSettings(t.Context(), fixtureZoneID)
				value := settings.Values[flattenCNAMEKey].Boolean
				if err != nil || value == nil || *value != want {
					t.Fatalf("read settings = %+v, %v", settings, err)
				}
			}
			read(false)
			err := client.PatchZoneSettings(t.Context(), fixtureZoneID, connector.ZoneSettingsPatch{
				Set: map[string]connector.SettingValue{flattenCNAMEKey: {Boolean: new(true)}},
			})
			if test.writable && err != nil || !test.writable && !errors.Is(err, connector.ErrUnsupported) {
				t.Fatalf("patch settings = %v with writable=%v", err, test.writable)
			}
			read(test.writable)
		})
	}
}
