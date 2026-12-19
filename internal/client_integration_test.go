//go:build integration

package internal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
)

func TestCloudflareFixtureZonesAndDNSSEC(t *testing.T) {
	dispatch := newCloudflareFixture(t)

	if got := dispatch(abi.Probe, nil); got != (connector.Profile{DaemonType: providerName, Version: "v4"}) {
		t.Fatalf("Probe() = %+v", got)
	}
	zones := dispatch(abi.ListZonesPage, connector.PageInput{Limit: 5}).(connector.Page[connector.ZoneMetadata])
	if len(zones.Items) != 1 || zones.Items[0].ID != fixtureZoneID || zones.Items[0].DNSSEC == nil || *zones.Items[0].DNSSEC {
		t.Fatalf("ListZonesPage() = %+v", zones)
	}
	metadata := dispatch(abi.GetZoneMetadata, nil).(connector.ZoneMetadata)
	if metadata.ID != fixtureZoneID || metadata.DNSSEC == nil || *metadata.DNSSEC || !metadata.DeleteZone {
		t.Fatalf("GetZoneMetadata() = %+v", metadata)
	}
	gotZone := dispatch(abi.GetZone, nil).(connector.Zone)
	if gotZone.Name != "example.test." || gotZone.Capabilities == nil || !gotZone.Capabilities.WriteRecords || gotZone.Capabilities.WriteRRsets ||
		!gotZone.Capabilities.ViewSOA || !gotZone.Capabilities.DeleteZone || gotZone.Serial == nil || *gotZone.Serial != 2026112501 {
		t.Fatalf("GetZone() = %+v", gotZone)
	}
	if len(gotZone.PublishedRRsets) != 2 || gotZone.PublishedRRsets[1].Type != "NS" || len(gotZone.PublishedRRsets[1].Records) != 2 {
		t.Fatalf("published records = %+v", gotZone.PublishedRRsets)
	}
	dnssec := dispatch(abi.GetDNSSEC, nil).(connector.DNSSEC)
	if dnssec.Enabled || dnssec.Active == nil || *dnssec.Active {
		t.Fatalf("GetDNSSEC() = %+v", dnssec)
	}
}

func TestCloudflareFixtureRecordLifecycle(t *testing.T) {
	dispatch := newCloudflareFixture(t)

	proxied := true
	input := connector.IndividualRecordInput{
		Name: "www.example.test.", Type: "A", Content: "192.0.2.1", AutomaticTTL: true,
		Options: map[string]connector.SettingValue{proxiedKey: {Boolean: &proxied}},
	}
	record := dispatch(abi.CreateRecord, input).(connector.IndividualRecord)
	if record.ID != fixtureRecordID || !record.AutomaticTTL || record.Options[proxiedKey].Boolean == nil || !*record.Options[proxiedKey].Boolean {
		t.Fatalf("CreateRecord() = %+v", record)
	}
	records := dispatch(abi.ListRecordsPage, connector.PageInput{Limit: 5}).(connector.Page[connector.IndividualRecord])
	if len(records.Items) != 1 || records.Items[0].ID != fixtureRecordID {
		t.Fatalf("ListRecordsPage() = %+v", records)
	}
	proxied = false
	input.Content = "192.0.2.2"
	input.AutomaticTTL, input.TTL = false, 300
	dispatch(abi.UpdateRecord, input)
	record = dispatch(abi.GetRecord, nil).(connector.IndividualRecord)
	if record.Content != input.Content || record.TTL != 300 || record.AutomaticTTL ||
		record.Options[proxiedKey].Boolean == nil || *record.Options[proxiedKey].Boolean {
		t.Fatalf("GetRecord() after update = %+v", record)
	}
	dispatch(abi.DeleteRecord, nil)
	if remaining := dispatch(abi.ListRecords, nil).([]connector.IndividualRecord); len(remaining) != 0 {
		t.Fatalf("ListRecords() after delete = %+v", remaining)
	}
}

func fixtureExchange(t *testing.T) Exchange {
	t.Helper()
	const zonePath = "/client/v4/zones/" + fixtureZoneID
	const recordPath = zonePath + "/dns_records"
	const zone = `{"id":"` + fixtureZoneID + `","name":"example.test","type":"full","account":{"id":"` + fixtureAccountID + `"}}`
	var mu sync.Mutex
	stored := make(map[string]json.RawMessage)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept := "application/json"
		if r.URL.Path == recordPath+"/export" {
			accept = "text/plain"
		}
		if r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("Accept") != accept {
			http.Error(w, "missing credentials or accept header", http.StatusUnauthorized)
			return
		}

		mu.Lock()
		defer mu.Unlock()
		id := strings.TrimPrefix(r.URL.Path, recordPath+"/")
		var result json.RawMessage
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/client/v4/zones" && r.URL.Query().Get("account.id") == fixtureAccountID:
			result = json.RawMessage("[" + zone + "]")
		case r.Method == http.MethodGet && r.URL.Path == zonePath:
			result = json.RawMessage(zone)
		case r.Method == http.MethodGet && r.URL.Path == zonePath+"/dnssec":
			result = json.RawMessage(`{"status":"disabled","modified_on":null}`)
		case r.Method == http.MethodGet && r.URL.Path == recordPath+"/export":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, fixtureSOA)
			return
		case r.Method == http.MethodPost && r.URL.Path == recordPath,
			r.Method == http.MethodPatch && stored[id] != nil:
			if r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "missing content type", http.StatusBadRequest)
				return
			}
			var record map[string]any
			if err := json.NewDecoder(r.Body).Decode(&record); err != nil {
				http.Error(w, "invalid record", http.StatusBadRequest)
				return
			}
			if r.Method == http.MethodPost {
				id = fixtureRecordID
				if stored[id] != nil {
					id = "0123456789abcdef0000000000000004"
				}
			}
			record["id"] = id
			record["proxiable"] = true
			raw, err := json.Marshal(record)
			if err != nil {
				http.Error(w, "invalid fixture", http.StatusInternalServerError)
				return
			}
			stored[id], result = raw, raw
		case r.Method == http.MethodGet && r.URL.Path == recordPath:
			query := r.URL.Query()
			if !query.Has("cursor") || query.Get("cursor") != "" || query.Has("page") || query.Has("prev_cursor") {
				http.Error(w, "expected initial cursor query", http.StatusBadRequest)
				return
			}
			items := make([]json.RawMessage, 0, len(stored))
			for _, raw := range stored {
				items = append(items, raw)
			}
			result, _ = json.Marshal(items)
		case r.Method == http.MethodGet && stored[id] != nil:
			result = stored[id]
		case r.Method == http.MethodDelete:
			if stored[id] == nil {
				t.Error("unexpected deletion of a missing record")
				http.NotFound(w, r)
				return
			}
			delete(stored, id)
			result, _ = json.Marshal(map[string]string{"id": id})
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Success bool            `json:"success"`
			Result  json.RawMessage `json:"result"`
		}{true, result})
	}))
	t.Cleanup(upstream.Close)

	return testExchange(upstream.URL+"/client/v4", "fixture-token")
}

// Stand in for the network binding Izena supplies to the connector.
func testExchange(endpoint, token string) Exchange {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, call abi.HTTPRequest) (abi.HTTPResponse, error) {
		request, err := http.NewRequestWithContext(ctx, call.Method,
			endpoint+"/"+strings.Join(call.Parts, "/"), bytes.NewReader(call.Body))
		if err != nil {
			return abi.HTTPResponse{}, err
		}
		request.URL.RawQuery = call.Query.Encode()
		request.Header = call.Headers.Clone()
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := client.Do(request)
		if err != nil {
			return abi.HTTPResponse{}, err
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, int64(call.Limit)))
		return abi.HTTPResponse{Status: response.StatusCode, Body: body}, err
	}
}

func newCloudflareFixture(t *testing.T) func(abi.Operation, any) any {
	t.Helper()
	host := fixtureExchange(t)
	return func(operation abi.Operation, input any) any {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		value, err := Dispatch(t.Context(), abi.Request{
			Operation: operation, Settings: fixtureSettings(), ZoneID: fixtureZoneID, RecordID: fixtureRecordID, Input: body,
		}, host)
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
		return value
	}
}

func TestCloudflareFixtureSameOwnerRecords(t *testing.T) {
	client, err := GuestClient(fixtureSettings(), nil, fixtureExchange(t))
	if err != nil {
		t.Fatal(err)
	}
	checkSameOwnerRecords(t, client, fixtureZoneID, "example.test.")
}

func checkSameOwnerRecords(t *testing.T, client *Client, zoneID, zoneName string) {
	t.Helper()
	ctx := t.Context()
	name := "izena-ci-" + strings.ToLower(rand.Text()) + "." + strings.TrimSuffix(zoneName, ".") + "."
	before, err := client.ListRecords(ctx, zoneID)
	if err != nil {
		t.Fatal("cannot read the initial record inventory")
	}
	existing := make(map[string]bool)
	pending := make(map[string]bool)
	t.Cleanup(func() {
		for id := range pending {
			if err := client.DeleteRecord(context.WithoutCancel(ctx), zoneID, id); err != nil && !errors.Is(err, connector.ErrNotFound) {
				t.Error("record cleanup failed")
			}
		}
	})
	for _, record := range before {
		if strings.EqualFold(record.Name, name) {
			t.Fatal("fixture owner is already in use")
		}
		existing[record.ID] = true
	}
	input := connector.IndividualRecordInput{Name: name, Type: "A", TTL: 300, Options: map[string]connector.SettingValue{proxiedKey: {Boolean: new(false)}}}
	create := func(content string) string {
		t.Helper()
		input.Content = content
		record, err := client.CreateRecord(ctx, zoneID, input)
		if err != nil || record.ID == "" || existing[record.ID] || pending[record.ID] || record.Name != name {
			t.Fatal("creation did not return a new fixture record")
		}
		pending[record.ID] = true
		if record.Type != "A" || record.Content != content {
			t.Fatal("created record has unexpected data")
		}
		return record.ID
	}
	first, second := create("192.0.2.10"), create("192.0.2.20")
	input.Content = "192.0.2.30"
	updated, err := client.UpdateRecord(ctx, zoneID, second, input)
	if err != nil || updated.ID != second || updated.Content != input.Content {
		t.Fatal("update did not return the targeted record")
	}
	check := func(want map[string]string) {
		t.Helper()
		records, err := client.ListRecords(ctx, zoneID)
		if err != nil {
			t.Fatal("record listing failed")
		}
		for _, record := range records {
			if record.Name == name {
				if content, ok := want[record.ID]; !ok || content != record.Content {
					t.Fatal("unexpected record for fixture owner")
				}
				delete(want, record.ID)
			}
		}
		if len(want) != 0 {
			t.Fatal("a record with the shared owner disappeared")
		}
	}
	check(map[string]string{first: "192.0.2.10", second: input.Content})
	// A failed request can have an unknown outcome. Never issue it twice.
	delete(pending, second)
	if err := client.DeleteRecord(ctx, zoneID, second); err != nil {
		t.Fatal("record deletion failed")
	}
	check(map[string]string{first: "192.0.2.10"})
}
