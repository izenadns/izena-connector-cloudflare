package internal

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
)

func TestDispatchCloudflareOperation(t *testing.T) {
	calls := 0
	var provider Provider
	exchange := func(_ context.Context, request abi.HTTPRequest) (abi.HTTPResponse, error) {
		calls++
		if request.Method != http.MethodGet || !reflect.DeepEqual(request.Parts, []string{"zones"}) ||
			request.Query.Get("account.id") != fixtureAccountID || request.Headers.Get("Accept") != "application/json" {
			t.Fatalf("unexpected probe request: %+v", request)
		}
		return abi.HTTPResponse{Status: http.StatusOK, Body: []byte(`{"success":true,"result":[]}`)}, nil
	}
	capabilities, _ := (&Client{}).Capabilities(t.Context())
	settings := fixtureSettings()
	tests := []struct {
		op    abi.Operation
		input string
		want  any
		err   error
	}{
		{op: abi.Describe, want: provider.Manifest()},
		{op: abi.PrepareSettings, want: connector.PreparedSettings{Settings: settings, TargetKey: fixtureAccountID}},
		{op: abi.Probe, want: connector.Profile{DaemonType: providerName, Version: "v4"}},
		{op: abi.Capabilities, want: capabilities},
		{op: abi.ListZonesPage, input: `[`, err: connector.ErrValidation},
		{op: abi.ListRecordsPage, input: `[`, err: connector.ErrValidation},
		{op: abi.CreateRecord, input: `[`, err: connector.ErrValidation},
		{op: abi.SetDNSSEC, input: "null", err: connector.ErrValidation},
		{op: abi.GetRRset, err: connector.ErrUnsupported},
		{op: abi.ListRRsetsPage, err: connector.ErrUnsupported},
		{op: abi.SubmitRecordBatch, err: connector.ErrUnsupported},
		{op: abi.RectifyZone, err: connector.ErrUnsupported},
		{op: abi.NotifyZone, err: connector.ErrUnsupported},
		{op: abi.AxfrZone, err: connector.ErrUnsupported},
		{op: "unknown_operation", err: connector.ErrUnsupported},
	}
	for _, test := range tests {
		t.Run(string(test.op), func(t *testing.T) {
			got, err := Dispatch(t.Context(), abi.Request{
				Operation: test.op, Input: []byte(test.input), Settings: settings, ZoneID: fixtureZoneID,
			}, exchange)
			if !errors.Is(err, test.err) {
				t.Fatalf("Dispatch() error = %v, want %v", err, test.err)
			}
			if test.want != nil && !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Dispatch() = %#v, want %#v", got, test.want)
			}
		})
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d, want one probe request", calls)
	}
}

func TestInventoryDefersSigningAndSharesZoneCheck(t *testing.T) {
	var provider Provider
	if !provider.Manifest().Inventory {
		t.Fatal("missing inventory operations")
	}
	var calls []string
	detail := testZoneFixture("full")
	records := recordTestResponse(`[`+recordTestAddress+`]`, `,"result_info":{"cursor":"more"}`)
	exchange := func(_ context.Context, req abi.HTTPRequest) (abi.HTTPResponse, error) {
		path := strings.Join(req.Parts, "/")
		calls = append(calls, path)
		switch path {
		case "zones":
			partial := testZoneFixture("partial")
			partial.ID, partial.Name = recordTestID, "partial.test"
			return zoneResponse(t, []zoneFixture{testZoneFixture("full"), partial}), nil
		case "zones/" + fixtureZoneID:
			return zoneResponse(t, detail), nil
		case "zones/" + fixtureZoneID + "/dnssec":
			return zoneResponse(t, map[string]string{"status": "active"}), nil
		case "zones/" + fixtureZoneID + "/dns_records/export":
			return abi.HTTPResponse{Status: 200, Body: []byte(fixtureSOA)}, nil
		case "zones/" + fixtureZoneID + "/dns_records":
			if !req.Query.Has("cursor") || req.Query.Get("per_page") != "1000" {
				t.Fatalf("first page query %v", req.Query)
			}
			return records, nil
		}
		t.Fatalf("unexpected route %s", path)
		return abi.HTTPResponse{}, nil
	}
	request := abi.Request{Operation: abi.ListInventoryPage, Settings: fixtureSettings(), Input: []byte(`{"Limit":50}`)}
	result, err := Dispatch(t.Context(), request, exchange)
	page, ok := result.(connector.InventoryPage)
	if err != nil || !ok || page.RecordModel != connector.RecordModelIndividual || len(page.Items) != 2 || len(calls) != 1 ||
		page.Items[0].ID != fixtureZoneID || page.Items[0].Name != "example.test." || !page.Items[0].DNSSECDeferred ||
		page.Items[0].DNSSEC != nil || page.Items[1].Kind != "partial" || page.Items[1].DNSSECDeferred {
		t.Fatalf("catalog = %+v, %v, calls %v", result, err, calls)
	}
	request = abi.Request{Operation: abi.GetZoneInventory, Settings: fixtureSettings(), ZoneID: fixtureZoneID}
	calls = nil
	result, err = Dispatch(t.Context(), request, exchange)
	observed, ok := result.(abi.ZoneInventory)
	if err != nil || !ok || len(calls) != 4 || calls[0] != "zones/"+fixtureZoneID || observed.Zone.DNSSEC == nil || !*observed.Zone.DNSSEC || len(observed.Zone.PublishedRRsets) != 2 ||
		len(observed.Records.Items) != 1 || observed.Records.Items[0].ID != recordTestID || observed.Records.NextCursor != "more" || observed.RecordLimit != 1000 {
		t.Fatalf("zone = %+v, %v, calls %v", result, err, calls)
	}
	records = recordTestResponse(`[{}]`, "")
	result, err = Dispatch(t.Context(), request, exchange)
	observed, ok = result.(abi.ZoneInventory)
	if !errors.Is(err, connector.ErrMalformed) || !ok || observed.Zone.DNSSEC == nil || !*observed.Zone.DNSSEC {
		t.Fatalf("record failure lost signing: %+v, %v", result, err)
	}
	detail.Name = ""
	calls = nil
	result, err = Dispatch(t.Context(), request, exchange)
	observed, ok = result.(abi.ZoneInventory)
	if !errors.Is(err, connector.ErrMalformed) || !ok || observed.Zone.DNSSEC == nil || !*observed.Zone.DNSSEC || len(calls) != 2 {
		t.Fatalf("missing name lost signing: %+v, %v, calls %v", result, err, calls)
	}
	detail.ID = recordTestID
	calls = nil
	if _, err = Dispatch(t.Context(), request, exchange); !errors.Is(err, connector.ErrMalformed) || len(calls) != 1 {
		t.Fatalf("mismatched ID: %v, calls %v", err, calls)
	}
	detail = testZoneFixture("full")
	request.Settings[accountIDKey] = recordTestAccount
	calls = nil
	if _, err = Dispatch(t.Context(), request, exchange); !errors.Is(err, connector.ErrNotFound) || len(calls) != 1 {
		t.Fatalf("foreign zone: %v, calls %v", err, calls)
	}
}
