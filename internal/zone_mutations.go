package internal

import (
	"context"
	"net/http"
	"strings"

	"github.com/izenadns/izena-connector-interface/connector"
)

const zoneDNSSECKey = "dnssec"

type zoneCreateWire struct {
	Account zoneAccountWire `json:"account"`
	Name    string          `json:"name"`
	Type    string          `json:"type"`
}

type zoneUpdateWire struct {
	Type string `json:"type"`
}

func (c *Client) CreateZone(ctx context.Context, input connector.ZoneCreateInput) (connector.Zone, error) {
	if input.Kind != zoneKindFull && input.Kind != zoneKindPartial {
		return connector.Zone{}, &connector.Error{Kind: connector.ErrUnsupported, Code: "unsupported_zone_kind"}
	}
	name := strings.TrimSuffix(input.Name, ".")
	if !validZoneName(name) {
		return connector.Zone{}, &connector.Error{Kind: connector.ErrValidation, Code: "invalid_zone_name"}
	}
	var flatten, signing *bool
	for key, values := range input.Settings {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			return connector.Zone{}, &connector.Error{Kind: connector.ErrValidation, Code: "invalid_zone_settings"}
		}
		switch {
		case key == flattenCNAMEKey:
			flatten = new(values[0] == "true")
		case key == zoneDNSSECKey && input.Kind == zoneKindFull:
			signing = new(values[0] == "true")
		default:
			return connector.Zone{}, &connector.Error{Kind: connector.ErrValidation, Code: "invalid_zone_settings"}
		}
	}

	body := zoneCreateWire{Account: zoneAccountWire{ID: c.accountID}, Name: name, Type: input.Kind}
	var wire zoneWire
	if _, err := c.request(ctx, http.MethodPost, []string{"zones"}, nil, body, &wire); err != nil {
		return connector.Zone{}, err
	}
	if c.validateZone(wire, "") != nil || wire.Type != input.Kind || !strings.EqualFold(strings.TrimSuffix(wire.Name, "."), name) {
		return connector.Zone{}, &connector.Error{Kind: connector.ErrMalformed, Code: "unexpected_created_zone"}
	}
	zone := decodeZone(wire)
	zone.Capabilities = zoneCapabilities(wire)
	if flatten != nil {
		fields := zone.Capabilities.Settings
		if len(fields) == 0 || fields[0].ReadOnly {
			return connector.Zone{}, zoneConfigurationError("CNAME flattening requires a paid zone plan.")
		}
		if err := c.writeCNAMEFlattening(ctx, zone.ID, flatten); err != nil {
			return connector.Zone{}, zoneConfigurationError("Cloudflare did not confirm the requested CNAME flattening setting.")
		}
	}
	if signing != nil {
		if err := c.writeDNSSEC(ctx, zone.ID, *signing); err != nil {
			return connector.Zone{}, zoneConfigurationError("Cloudflare did not confirm the requested DNSSEC signing setting.")
		}
	}
	return zone, nil
}

func zoneConfigurationError(detail string) error {
	return &connector.Error{
		Kind:   connector.ErrUnavailable,
		Code:   "zone_creation_settings_incomplete",
		Detail: "The zone was created. " + detail + " Open the zone to check its settings.",
	}
}

func (c *Client) UpdateZone(ctx context.Context, id string, input connector.ZoneUpdateInput) (connector.ZoneUpdateResult, error) {
	wire, err := c.readZone(ctx, id)
	if err != nil {
		return connector.ZoneUpdateResult{}, err
	}
	metadata := zoneMetadata(wire)
	result := connector.ZoneUpdateResult{Previous: &metadata}
	if wire.Type == input.Kind {
		return result, nil
	}
	kinds := zoneUpdateKinds(wire)
	if len(kinds) == 0 || kinds[0] != input.Kind {
		return result, &connector.Error{Kind: connector.ErrUnsupported, Code: "unsupported_zone_conversion"}
	}
	result.Attempted = true
	_, err = c.request(ctx, http.MethodPatch, []string{"zones", id}, nil, zoneUpdateWire{Type: input.Kind}, nil)
	return result, err
}

func (c *Client) DeleteZone(ctx context.Context, id string) error {
	if _, err := c.readZone(ctx, id); err != nil {
		return err
	}
	_, err := c.request(ctx, http.MethodDelete, []string{"zones", id}, nil, nil, nil)
	return err
}

var _ connector.ZoneMutator = (*Client)(nil)
