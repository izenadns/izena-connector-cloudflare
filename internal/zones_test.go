package internal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
)

const fixtureSOA = `$ORIGIN example.test.
$TTL 3600
@ IN SOA ns1.example.net. hostmaster.example.net. (
    2026112501 ; serial
    10000 2400 604800 1800 )
@ IN NS ns1.example.net.
@ IN NS ns2.example.net.
delegated IN NS someone.example.net.
`

func TestZoneReadsUseOpaqueIDs(t *testing.T) {
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 && req.Parts[2] == "dnssec" {
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		}
		if len(req.Parts) == 4 {
			assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID, "dns_records", "export")
			if req.Query.Get("name.exact") != "example.test" || req.Query.Get("type") != "A" ||
				req.Query.Get("match") != "all" || req.Query.Get("include_generated_records") != "true" {
				t.Fatalf("zone export query = %v", req.Query)
			}
			return abi.HTTPResponse{Status: http.StatusOK, Body: []byte(fixtureSOA)}, nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID)
		return zoneResponse(t, testZoneFixture("full")), nil
	}}
	zone, err := client.GetZone(t.Context(), fixtureZoneID)
	if err != nil || zone.ID != fixtureZoneID || zone.Name != "example.test." ||
		zone.Kind != zoneKindFull || zone.DNSSEC == nil || !*zone.DNSSEC || zone.Capabilities == nil || len(zone.RRsets) != 0 {
		t.Fatalf("GetZone() = %+v, %v", zone, err)
	}
	wantSOA := connector.PublishedRRset{
		Name: "example.test.", Type: "SOA", TTL: new(int64(3600)),
		Records: []string{"ns1.example.net. hostmaster.example.net. 2026112501 10000 2400 604800 1800"},
	}
	wantNameservers := connector.PublishedRRset{
		Name: "example.test.", Type: "NS", TTL: new(int64(3600)),
		Records: []string{"ns1.example.net.", "ns2.example.net."},
	}
	if !zone.Capabilities.ViewSOA || zone.Capabilities.EditSOA || zone.Serial == nil || *zone.Serial != 2026112501 ||
		!reflect.DeepEqual(zone.PublishedRRsets, []connector.PublishedRRset{wantSOA, wantNameservers}) {
		t.Fatalf("GetZone() SOA = %+v, %+v, %v", zone.Capabilities, zone.PublishedRRsets, zone.Serial)
	}
	metadata, err := client.GetZoneMetadata(t.Context(), fixtureZoneID)
	if err != nil || metadata.Name != zone.Name || metadata.ID != zone.ID || metadata.Kind != zone.Kind ||
		metadata.DNSSEC == nil || !*metadata.DNSSEC || metadata.DNSSECUnavailable {
		t.Fatalf("GetZoneMetadata() = %+v, %v", metadata, err)
	}
	if _, err := client.GetZone(t.Context(), "example.test."); !errors.Is(err, connector.ErrValidation) {
		t.Fatalf("GetZone() by name = %v, want validation failure", err)
	}
}

func TestZoneRetainsDNSSECWhenSOAExportFails(t *testing.T) {
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		switch len(req.Parts) {
		case 3:
			assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID, "dnssec")
			return zoneResponse(t, map[string]string{"status": "disabled"}), nil
		case 4:
			assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID, "dns_records", "export")
			return abi.HTTPResponse{Status: http.StatusServiceUnavailable}, nil
		default:
			assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID)
			return zoneResponse(t, testZoneFixture("full")), nil
		}
	}}
	zone, err := client.GetZone(t.Context(), fixtureZoneID)
	if err != nil || zone.Capabilities == nil || !zone.Capabilities.ViewSOA ||
		!zone.RecordInventoryIncomplete || zone.DNSSECDetails == nil || zone.Serial != nil {
		t.Fatalf("GetZone() = %+v, %v", zone, err)
	}
}

func TestZoneReadsRejectOtherAccounts(t *testing.T) {
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID)
		wire := testZoneFixture("full")
		wire.Account["id"] = "33333333333333333333333333333333"
		return zoneResponse(t, wire), nil
	}}
	if _, err := client.GetZone(t.Context(), fixtureZoneID); !errors.Is(err, connector.ErrNotFound) {
		t.Fatalf("GetZone() = %v, want not found", err)
	}
	if err := client.DeleteZone(t.Context(), fixtureZoneID); !errors.Is(err, connector.ErrNotFound) {
		t.Fatalf("DeleteZone() = %v, want not found before sending a mutation", err)
	}
}

func TestSecondaryZonesAreOutsideTheConnectorInventory(t *testing.T) {
	exchange := func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID)
		return zoneResponse(t, testZoneFixture("secondary")), nil
	}
	for _, test := range []struct {
		operation abi.Operation
		input     string
		want      error
	}{
		{abi.CheckZoneExists, "", connector.ErrNotFound},
		{abi.GetZone, "", connector.ErrUnsupported},
		{abi.GetZoneMetadata, "", connector.ErrUnsupported},
		{abi.ListRecordsPage, `{"Limit":5}`, connector.ErrUnsupported},
		{abi.GetRecord, "", connector.ErrUnsupported},
		{abi.GetZoneSettings, "", connector.ErrUnsupported},
		{abi.GetDNSSEC, "", connector.ErrUnsupported},
		{abi.SetDNSSEC, "true", connector.ErrUnsupported},
		{abi.SetDNSSEC, "false", connector.ErrUnsupported},
		{abi.DeleteZone, "", connector.ErrUnsupported},
		{abi.UpdateZone, `{"Kind":"full"}`, connector.ErrUnsupported},
		{abi.PatchZoneSettings, `{"Set":{"flatten_all_cnames":{"Boolean":true}}}`, connector.ErrUnsupported},
	} {
		_, err := Dispatch(t.Context(), abi.Request{Operation: test.operation, ZoneID: fixtureZoneID, RecordID: fixtureZoneID, Settings: fixtureSettings(), Input: []byte(test.input)}, exchange)
		if !errors.Is(err, test.want) {
			t.Fatalf("%s = %v, want %v", test.operation, err, test.want)
		}
	}
}

func TestListZonesPageRespectsSmallLimits(t *testing.T) {
	var upstreamPages []string
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 && req.Parts[2] == "dnssec" {
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		if req.Query.Get("account.id") != fixtureAccountID || req.Query.Get("per_page") != "5" ||
			req.Query.Get("type") != "full,partial,internal" {
			t.Fatalf("list query = %v", req.Query)
		}
		upstreamPages = append(upstreamPages, req.Query.Get("page"))
		items := make([]zoneFixture, 0, 5)
		for _, name := range []string{"a", "b", "c", "d", "e"} {
			zone := testZoneFixture("full")
			zone.Name = name + ".test"
			items = append(items, zone)
		}
		if req.Query.Get("page") == "2" {
			items = []zoneFixture{testZoneFixture("internal")}
		}
		return zonePageResponse(t, items, 2), nil
	}}
	input := connector.PageInput{Limit: 2}
	var names []string
	for range 4 {
		page, err := client.ListZonesPage(t.Context(), input)
		if err != nil || len(page.Items) > input.Limit {
			t.Fatalf("ListZonesPage() = %+v, %v", page, err)
		}
		for _, item := range page.Items {
			names = append(names, item.Name)
		}
		input.Cursor = page.NextCursor
	}
	if input.Cursor != "" || !reflect.DeepEqual(names, []string{"a.test.", "b.test.", "c.test.", "d.test.", "e.test.", "example.test."}) ||
		!reflect.DeepEqual(upstreamPages, []string{"1", "1", "1", "2"}) {
		t.Fatalf("collected %v from %v with final cursor %q", names, upstreamPages, input.Cursor)
	}
}

func TestListZonesCollectsPagesForAccount(t *testing.T) {
	var pages []string
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 && req.Parts[2] == "dnssec" {
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		pages = append(pages, req.Query.Get("page"))
		if req.Query.Get("per_page") != "5" || req.Query.Get("account.id") != fixtureAccountID {
			t.Fatalf("list query = %v", req.Query)
		}
		if req.Query.Get("page") == "1" {
			return zonePageResponse(t, []zoneFixture{testZoneFixture("full")}, 2), nil
		}
		return zoneResponse(t, []zoneFixture{testZoneFixture("secondary"), testZoneFixture("partial")}), nil
	}}
	first, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 5})
	if err != nil || len(first.Items) != 1 || first.NextCursor == "" || first.Items[0].DNSSEC == nil || !*first.Items[0].DNSSEC {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	second, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 20, Cursor: first.NextCursor})
	if err != nil || len(second.Items) != 1 || second.NextCursor != "" || second.Items[0].Kind != zoneKindPartial ||
		!reflect.DeepEqual(pages, []string{"1", "2"}) {
		t.Fatalf("second page = %+v, %v after pages %v", second, err, pages)
	}
}

func TestListZonesPageStopsAtEmptyFilteredResults(t *testing.T) {
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		assertZoneRequest(t, req, http.MethodGet, "zones")
		body := `{"success":true,"result":[],"result_info":{"total_pages":20,"total_count":1000}}`
		return abi.HTTPResponse{Status: http.StatusOK, Body: []byte(body)}, nil
	}}
	page, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 2, Cursor: "1:5/4"})
	if err != nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("ListZonesPage() = %+v, %v", page, err)
	}
}

func TestListZonesPageIgnoresUnfilteredCount(t *testing.T) {
	const body = `{"success":true,"result":[{"id":"` + fixtureZoneID + `","name":"example.test","type":"full","account":{"id":"` + fixtureAccountID + `"}}],"result_info":{"total_count":1000}}`
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 && req.Parts[2] == "dnssec" {
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		return abi.HTTPResponse{Status: http.StatusOK, Body: []byte(body)}, nil
	}}
	page, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 5})
	if err != nil || len(page.Items) != 1 || page.Items[0].DNSSEC == nil || !*page.Items[0].DNSSEC || page.NextCursor != "" {
		t.Fatalf("ListZonesPage() = %+v, %v", page, err)
	}
}

func TestZoneInventoryKeepsRowsWhenSigningCannotBeRead(t *testing.T) {
	tests := []struct {
		id          string
		kind        string
		status      string
		signing     *bool
		unavailable bool
	}{
		{id: fixtureZoneID, kind: zoneKindFull, status: "active", signing: new(true)},
		{id: "33333333333333333333333333333333", kind: zoneKindFull, unavailable: true},
		{id: "44444444444444444444444444444444", kind: zoneKindFull, status: "disabled", signing: new(false)},
		{id: "55555555555555555555555555555555", kind: zoneKindInternal},
	}
	var items []zoneFixture
	for _, test := range tests {
		wire := testZoneFixture(test.kind)
		wire.ID = test.id
		items = append(items, wire)
	}
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 4 {
			assertZoneRequest(t, req, http.MethodGet, "zones", tests[1].id, "dns_records", "export")
			return abi.HTTPResponse{Status: http.StatusOK, Body: []byte(fixtureSOA)}, nil
		}
		if len(req.Parts) == 3 {
			for _, test := range tests {
				if req.Parts[1] != test.id {
					continue
				}
				assertZoneRequest(t, req, http.MethodGet, "zones", test.id, "dnssec")
				if test.unavailable {
					return abi.HTTPResponse{Status: http.StatusNotFound}, nil
				}
				if test.status != "" {
					return zoneResponse(t, map[string]string{"status": test.status}), nil
				}
			}
			t.Fatalf("unexpected signing request: %+v", req)
		}
		if len(req.Parts) == 2 {
			assertZoneRequest(t, req, http.MethodGet, "zones", tests[1].id)
			return zoneResponse(t, items[1]), nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		return zoneResponse(t, items), nil
	}}
	page, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 3})
	if err != nil || len(page.Items) != 3 || page.NextCursor == "" {
		t.Fatalf("ListZonesPage() = %+v, %v", page, err)
	}
	for i, item := range page.Items {
		test := tests[i]
		if item.ID != test.id || item.DNSSECUnavailable != test.unavailable || !reflect.DeepEqual(item.DNSSEC, test.signing) {
			t.Fatalf("page item %d = %+v, want %+v", i, item, test)
		}
	}
	last, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 3, Cursor: page.NextCursor})
	if want := tests[len(tests)-1]; err != nil || len(last.Items) != 1 || last.NextCursor != "" ||
		last.Items[0].ID != want.id || last.Items[0].DNSSECUnavailable || last.Items[0].DNSSEC != nil {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	metadata, err := client.GetZoneMetadata(t.Context(), tests[1].id)
	if err != nil || metadata.ID != tests[1].id || metadata.DNSSEC != nil || !metadata.DNSSECUnavailable {
		t.Fatalf("GetZoneMetadata() = %+v, %v", metadata, err)
	}
	zone, err := client.GetZone(t.Context(), tests[1].id)
	if err != nil || zone.ID != tests[1].id || zone.DNSSEC != nil || !zone.DNSSECUnavailable || zone.Serial == nil || *zone.Serial != 2026112501 {
		t.Fatalf("GetZone() = %+v, %v", zone, err)
	}
}

func TestListZonesPageOnlyEnrichesDNSSECZoneKindsWithinBudget(t *testing.T) {
	var statusReads int
	client := Client{accountID: fixtureAccountID, exchange: func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 {
			statusReads++
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		return zoneResponse(t, []zoneFixture{
			testZoneFixture(zoneKindFull), testZoneFixture(zoneKindPartial),
			testZoneFixture(zoneKindFull), testZoneFixture(zoneKindFull),
			testZoneFixture(zoneKindInternal), testZoneFixture(zoneKindFull),
		}), nil
	}}
	page, err := client.ListZonesPage(t.Context(), connector.PageInput{Limit: 10})
	if err != nil || len(page.Items) != 5 || page.NextCursor == "" || statusReads != 3 ||
		page.Items[4].Kind != zoneKindInternal || page.Items[4].DNSSEC != nil {
		t.Fatalf("page = %+v, %v, DNSSEC calls = %d", page, err, statusReads)
	}
}

func TestZoneInventoryAbortsWhenCanceledDuringDNSSECRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := Client{accountID: fixtureAccountID, exchange: func(ctx context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		if len(req.Parts) == 3 {
			assertZoneRequest(t, req, http.MethodGet, "zones", fixtureZoneID, "dnssec")
			cancel()
			return abi.HTTPResponse{}, ctx.Err()
		}
		assertZoneRequest(t, req, http.MethodGet, "zones")
		return zoneResponse(t, []zoneFixture{testZoneFixture(zoneKindFull)}), nil
	}}
	page, err := client.ListZonesPage(ctx, connector.PageInput{Limit: 3})
	if !errors.Is(err, context.Canceled) || len(page.Items) != 0 {
		t.Fatalf("ListZonesPage() = %+v, %v, want cancellation", page, err)
	}
}

// The HTTP fixtures describe upstream JSON independently of the client decoder.
type zoneFixture struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Account map[string]string `json:"account"`
	Plan    map[string]string `json:"plan,omitempty"`
}

func testZoneFixture(kind string) zoneFixture {
	return zoneFixture{
		ID: fixtureZoneID, Name: "example.test", Type: kind,
		Account: map[string]string{"id": fixtureAccountID},
	}
}

func zonePageResponse(t *testing.T, items []zoneFixture, totalPages int) abi.HTTPResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"success": true, "result": items,
		"result_info": map[string]int{"total_pages": totalPages},
	})
	if err != nil {
		t.Fatal(err)
	}
	return abi.HTTPResponse{Status: http.StatusOK, Body: body}
}

func zoneResponse(t *testing.T, result any) abi.HTTPResponse {
	t.Helper()
	body, err := json.Marshal(struct {
		Success bool `json:"success"`
		Result  any  `json:"result"`
	}{Success: true, Result: result})
	if err != nil {
		t.Fatal(err)
	}
	return abi.HTTPResponse{Status: http.StatusOK, Body: body}
}

func assertZoneRequest(t *testing.T, req abi.HTTPRequest, method string, parts ...string) {
	t.Helper()
	if req.Method != method || !reflect.DeepEqual(req.Parts, parts) {
		t.Fatalf("HTTP request = %s %v, want %s %v", req.Method, req.Parts, method, parts)
	}
}
