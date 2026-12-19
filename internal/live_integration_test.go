//go:build integration && live

package internal

import (
	"os"
	"strings"
	"testing"

	"github.com/izenadns/izena-connector-interface/connector"
)

func TestCloudflareLiveRecordLifecycle(t *testing.T) {
	token := strings.TrimSpace(os.Getenv("IZENA_CLOUDFLARE_API_TOKEN"))
	account := strings.ToLower(strings.TrimSpace(os.Getenv("IZENA_CLOUDFLARE_ACCOUNT_ID")))
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(os.Getenv("IZENA_CLOUDFLARE_ZONE"))), ".")
	if token == "" || !validID(account) || !validZoneName(name) {
		t.Fatal("set IZENA_CLOUDFLARE_API_TOKEN, IZENA_CLOUDFLARE_ACCOUNT_ID and IZENA_CLOUDFLARE_ZONE")
	}
	client, err := GuestClient(map[string]string{baseURLKey: baseURL, accountIDKey: account}, nil, testExchange(baseURL, token))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := client.Probe(ctx); err != nil {
		t.Fatal("Cloudflare probe failed")
	}
	find := func() string {
		t.Helper()
		input := connector.PageInput{Limit: 50}
		for {
			page, err := client.ListZonesPage(ctx, input)
			if err != nil {
				t.Fatal("Cloudflare zone listing failed")
			}
			for _, zone := range page.Items {
				if strings.EqualFold(strings.TrimSuffix(zone.Name, "."), name) {
					if zone.Kind != zoneKindFull || zone.ID == "" {
						t.Fatal("the test requires a full zone")
					}
					return zone.ID
				}
			}
			if page.NextCursor == "" {
				return ""
			}
			if page.NextCursor == input.Cursor {
				t.Fatal("zone cursor did not advance")
			}
			input.Cursor = page.NextCursor
		}
	}
	id := find()
	if id == "" {
		zone, err := client.CreateZone(ctx, connector.ZoneCreateInput{Name: name, Kind: zoneKindFull})
		if err != nil {
			// A concurrent seed may have created the same zone.
			id = find()
			if id == "" {
				t.Fatal("fixture zone creation failed")
			}
		} else if zone.ID == "" || zone.Kind != zoneKindFull || !strings.EqualFold(strings.TrimSuffix(zone.Name, "."), name) {
			t.Fatal("unexpected created zone")
		} else {
			id = zone.ID
		}
	}
	zone, err := client.GetZone(ctx, id)
	if err != nil || zone.Capabilities == nil || !zone.Capabilities.WriteRecords {
		t.Fatal("the fixture zone does not support individual record writes")
	}
	checkSameOwnerRecords(t, client, id, name)
}
