package internal

import (
	"context"
	"net/http"
	"strings"

	"github.com/izenadns/izena-connector-interface/connector"
)

const flattenCNAMEKey = "flatten_all_cnames"

type zoneSettingsWire struct {
	FlattenAllCNAMEs *bool `json:"flatten_all_cnames,omitempty"`
}

func zoneSettingFields(zone zoneWire) []connector.SettingField {
	if !zoneSupportsRecordWrites(zone.Type) {
		return nil
	}
	plan := strings.ToLower(zone.Plan.LegacyID)
	writable := plan == "pro" || plan == "business" || plan == "enterprise"
	return []connector.SettingField{{
		Key: flattenCNAMEKey, Label: "Flatten all CNAME records",
		Kind: connector.SettingBoolean, ReadOnly: !writable,
	}}
}

func (c *Client) GetZoneSettings(ctx context.Context, zoneID string) (connector.ZoneSettings, error) {
	zone, err := c.readZone(ctx, zoneID)
	if err != nil {
		return connector.ZoneSettings{}, err
	}
	if len(zoneSettingFields(zone)) == 0 {
		return connector.ZoneSettings{}, connector.ErrUnsupported
	}
	var response zoneSettingsWire
	if _, err := c.request(ctx, http.MethodGet, []string{"zones", zoneID, "dns_settings"}, nil, nil, &response); err != nil {
		return connector.ZoneSettings{}, err
	}
	values := make(map[string]connector.SettingValue)
	if response.FlattenAllCNAMEs != nil {
		values[flattenCNAMEKey] = connector.SettingValue{Boolean: response.FlattenAllCNAMEs}
	}
	return connector.ZoneSettings{Values: values}, nil
}

func (c *Client) PatchZoneSettings(ctx context.Context, zoneID string, patch connector.ZoneSettingsPatch) error {
	zone, err := c.readZone(ctx, zoneID)
	if err != nil {
		return err
	}
	fields := zoneSettingFields(zone)
	if len(fields) == 0 || fields[0].ReadOnly || len(patch.Reset) > 0 {
		return connector.ErrUnsupported
	}
	value, exists := patch.Set[flattenCNAMEKey]
	if !exists || len(patch.Set) != 1 ||
		value.Boolean == nil || value.String != nil || value.Integer != nil || value.StringList != nil {
		return connector.ErrValidation
	}
	return c.writeCNAMEFlattening(ctx, zoneID, value.Boolean)
}

func (c *Client) writeCNAMEFlattening(ctx context.Context, zoneID string, enabled *bool) error {
	_, err := c.request(ctx, http.MethodPatch, []string{"zones", zoneID, "dns_settings"},
		nil, zoneSettingsWire{FlattenAllCNAMEs: enabled}, nil)
	return err
}

var _ connector.ZoneSettingsOperations = (*Client)(nil)
