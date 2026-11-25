package internal

import (
	"slices"
	"testing"

	"github.com/izenadns/izena-connector-interface/connector"
)

func TestCapabilitiesAdvertiseIndividualRecords(t *testing.T) {
	got, err := (&Client{}).Capabilities(t.Context())
	if err != nil || got.Provider != providerID || got.RecordModel != connector.RecordModelIndividual ||
		!slices.Contains(got.RecordTypes, "A") || len(got.ZoneKinds) != 2 ||
		!got.Pagination.Zones || !got.Pagination.Records || got.Pagination.RRsets ||
		len(got.Actions) != 0 || got.DNSSEC.Signing != connector.SigningSupported {
		t.Fatalf("Capabilities() = %+v, %v", got, err)
	}
	for i, want := range [][]string{{flattenCNAMEKey, zoneDNSSECKey}, {flattenCNAMEKey}} {
		fields := got.ZoneKinds[i].Fields
		var keys []string
		for _, field := range fields {
			keys = append(keys, field.Key)
		}
		if !slices.Equal(keys, want) {
			t.Fatalf("%s creation fields = %v, want %v", got.ZoneKinds[i].ID, keys, want)
		}
	}
}

func TestZoneCapabilitiesExposeCloudflareRecordOptions(t *testing.T) {
	capabilities := zoneCapabilities(zoneWire{Type: zoneKindFull})
	if !capabilities.WriteRecords || len(capabilities.RecordTypes) == 0 || capabilities.WriteRRsets || capabilities.TTL == nil || !capabilities.TTL.Automatic ||
		!slices.Equal(capabilities.ManagedRecordTypes, []string{"DNSKEY", "DS"}) ||
		len(capabilities.RecordOptions) != 1 || capabilities.RecordOptions[0].Key != proxiedKey ||
		capabilities.RecordOptions[0].Kind != connector.SettingBoolean {
		t.Fatalf("zoneCapabilities() = %+v", capabilities)
	}
	if capabilities := zoneCapabilities(zoneWire{Type: zoneKindInternal}); capabilities.WriteRecords || len(capabilities.RecordTypes) != 0 {
		t.Fatalf("internal zoneCapabilities() = %+v", capabilities)
	}
	option := capabilities.RecordOptions[0]
	if option.Create == nil || option.Create.Default.Boolean == nil || *option.Create.Default.Boolean ||
		!slices.Equal(option.Create.Types, []string{"A", "AAAA", "CNAME"}) {
		t.Fatalf("proxy creation metadata = %+v", option.Create)
	}
}
