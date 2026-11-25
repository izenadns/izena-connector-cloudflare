package internal

import (
	"context"
	"slices"
	"strings"

	"github.com/izenadns/izena-connector-interface/connector"
)

const (
	proxiedKey        = "proxied"
	maxRecordComments = 1
)

var proxyRecordTypes = []string{"A", "AAAA", "CNAME"}

func (c *Client) Capabilities(ctx context.Context) (connector.ServerCapabilities, error) {
	return connector.ServerCapabilities{
		Provider:    providerID,
		ZoneKinds:   zoneKindOptions(),
		RecordModel: connector.RecordModelIndividual,
		RecordTypes: creatableRecordTypes(),
		Pagination:  connector.PaginationCapabilities{Zones: true, Records: true},
		DNSSEC:      dnssecCapabilities(zoneKindFull),
	}, nil
}

func zoneCapabilities(zone zoneWire) *connector.ZoneCapabilities {
	capabilities := &connector.ZoneCapabilities{
		RecordModel:        connector.RecordModelIndividual,
		UpdateZoneKinds:    zoneUpdateKinds(zone),
		Settings:           zoneSettingFields(zone),
		DeleteZone:         zoneMetadata(zone).DeleteZone,
		ViewSOA:            zone.Type == zoneKindFull,
		ManagedRecordTypes: []string{"DNSKEY", "DS"},
		DNSSEC:             dnssecCapabilities(zone.Type),
	}
	if zoneSupportsRecordWrites(zone.Type) {
		capabilities.WriteRecords = true
		capabilities.RecordTypes = creatableRecordTypes()
		capabilities.TTL = recordTTLCapabilities(zone.Plan.LegacyID)
		capabilities.RecordComments = true
		capabilities.MaxRecordComments = maxRecordComments
		capabilities.RecordOptions = []connector.RecordOption{{
			SettingField: connector.SettingField{
				Key: proxiedKey, Label: "Proxied", Kind: connector.SettingBoolean,
				Description: "Configure Cloudflare proxying. Proxying one A or AAAA record affects all A and AAAA records at that name.",
			},
			RequiresAutomaticTTL: new(true),
			Create: &connector.RecordOptionCreation{
				Types: slices.Clone(proxyRecordTypes), Default: connector.SettingValue{Boolean: new(false)},
			},
		}}
	}
	return capabilities
}

func recordTTLCapabilities(plan string) *connector.TTLCapabilities {
	result := &connector.TTLCapabilities{Maximum: new(int64(86400)), Automatic: true}
	switch strings.ToLower(plan) {
	case "enterprise":
		result.Minimum = new(int64(30))
	case "free", "pro", "business":
		result.Minimum = new(int64(60))
	}
	return result
}

func zoneSupportsRecordWrites(kind string) bool {
	return kind == zoneKindFull || kind == zoneKindPartial
}

func dnssecCapabilities(kind string) connector.DNSSECCapabilities {
	if kind == zoneKindFull {
		return connector.DNSSECCapabilities{Inspect: true, KeyMetadata: true, Signing: connector.SigningSupported}
	}
	return connector.DNSSECCapabilities{Signing: connector.SigningUnsupported}
}

func zoneUpdateKinds(wire zoneWire) []string {
	// Cloudflare restricts zone type edits to Enterprise and individually
	// enabled zones. The API does not report individual enablement.
	if !strings.EqualFold(wire.Plan.LegacyID, "enterprise") {
		return nil
	}
	switch wire.Type {
	case zoneKindFull:
		return []string{zoneKindPartial}
	case zoneKindPartial:
		return []string{zoneKindFull}
	default:
		return nil
	}
}

func zoneKindOptions() []connector.ZoneKindOption {
	flatten := connector.ZoneCreationField{
		Key: flattenCNAMEKey, Label: "Flatten all CNAME records",
		Description: "Enter true or false. Requires a paid zone plan. Leave blank to use the account default.",
	}
	signing := connector.ZoneCreationField{
		Key: zoneDNSSECKey, Label: "Enable DNSSEC",
		Description: "Enter true to enable signing, or leave blank to use the account default.",
	}
	return []connector.ZoneKindOption{
		{ID: zoneKindFull, Label: "Full", Fields: []connector.ZoneCreationField{flatten, signing}},
		{ID: zoneKindPartial, Label: "Partial", Fields: []connector.ZoneCreationField{flatten}},
	}
}

func creatableRecordTypes() []string {
	return []string{
		"A", "AAAA", "CAA", "CNAME", "HTTPS", "MX",
		"NAPTR", "NS", "PTR", "SRV", "SSHFP", "SVCB", "TLSA", "TXT", "URI",
	}
}

func proxyRecordType(recordType string) bool {
	return slices.Contains(proxyRecordTypes, recordType)
}

var _ connector.PaginatedReadOperations = (*Client)(nil)
