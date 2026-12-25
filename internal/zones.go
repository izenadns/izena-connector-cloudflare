package internal

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
)

const (
	zoneKindFull       = "full"
	zoneKindPartial    = "partial"
	zoneKindInternal   = "internal"
	zoneInventoryTypes = zoneKindFull + "," + zoneKindPartial + "," + zoneKindInternal

	minZonePageSize = 5
	maxZonePageSize = 50
)

type zoneWire struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Account zoneAccountWire `json:"account"`
	Plan    struct {
		LegacyID string `json:"legacy_id"`
	} `json:"plan"`
}

type zoneAccountWire struct {
	ID string `json:"id"`
}

func (c *Client) ListZonesPage(ctx context.Context, input connector.PageInput) (connector.Page[connector.ZoneMetadata], error) {
	return c.listZonesPage(ctx, input, true)
}

func (c *Client) listZonesPage(ctx context.Context, input connector.PageInput, withDNSSEC bool) (connector.Page[connector.ZoneMetadata], error) {
	var result connector.Page[connector.ZoneMetadata]
	query, offset, err := zonePageQuery(input)
	if err != nil {
		return result, err
	}
	query.Set("account.id", c.accountID)
	query.Set("order", "name")
	query.Set("type", zoneInventoryTypes)

	var wire []zoneWire
	info, err := c.request(ctx, http.MethodGet, []string{"zones"}, query, nil, &wire)
	if err != nil {
		return result, err
	}
	pageSize, _ := strconv.Atoi(query.Get("per_page"))
	if wire == nil || len(wire) > pageSize {
		return result, &connector.Error{Kind: connector.ErrMalformed, Code: "malformed_zone_list"}
	}
	end := min(offset+min(input.Limit, pageSize), len(wire))
	position := min(offset, end)
	result.Items = make([]connector.ZoneMetadata, 0, end-position)
	// Keep the remaining upstream requests for rows that require DNSSEC reads.
	// Other zone kinds can use the rest of the requested page without enrichment.
	readsRemaining := abi.MaxHTTPCalls - 1
	for ; position < end; position++ {
		item := wire[position]
		if err := c.validateZone(item, ""); errors.Is(err, connector.ErrUnsupported) {
			continue
		} else if err != nil {
			return connector.Page[connector.ZoneMetadata]{}, err
		}
		if !withDNSSEC {
			metadata := zoneMetadata(item)
			metadata.DNSSECDeferred = dnssecCapabilities(item.Type).Inspect
			result.Items = append(result.Items, metadata)
			continue
		}
		if dnssecCapabilities(item.Type).Inspect {
			if readsRemaining == 0 {
				break
			}
			readsRemaining--
		}
		metadata, err := c.inventoryZoneMetadata(ctx, item)
		if err != nil {
			return connector.Page[connector.ZoneMetadata]{}, err
		}
		result.Items = append(result.Items, metadata)
	}
	if position < len(wire) {
		result.NextCursor = zoneCursor(query.Get("page"), query.Get("per_page"), position)
	} else if nextPage := nextZonePage(info, query, len(wire)); nextPage != "" {
		result.NextCursor = zoneCursor(nextPage, query.Get("per_page"), 0)
	}
	return result, nil
}

func (c *Client) GetZone(ctx context.Context, id string) (connector.Zone, error) {
	wire, err := c.readZone(ctx, id)
	if err != nil {
		return connector.Zone{}, err
	}
	return c.zoneDetails(ctx, wire)
}

func (c *Client) getZoneInventory(ctx context.Context, id string) (abi.ZoneInventory, error) {
	wire, err := c.readZone(ctx, id)
	if err != nil {
		// A malformed name prevents reading the apex. Signing only needs
		// a verified zone ID, account and supported kind.
		if wire.ID == id && wire.Account.ID == c.accountID && dnssecCapabilities(wire.Type).Inspect {
			if status, statusErr := c.readDNSSEC(ctx, id); statusErr == nil {
				return abi.ZoneInventory{Zone: connector.Zone{ID: id, DNSSEC: &status.Enabled}}, err
			}
		}
		return abi.ZoneInventory{}, err
	}
	zone, err := c.zoneDetails(ctx, wire)
	if err != nil {
		return abi.ZoneInventory{}, err
	}
	// The zone read above already verified ownership in this invocation.
	page, err := c.listRecordsPage(ctx, id, connector.PageInput{Limit: maxRecordPageSize})
	return abi.ZoneInventory{Zone: zone, Records: page, RecordLimit: maxRecordPageSize}, err
}

func (c *Client) zoneDetails(ctx context.Context, wire zoneWire) (connector.Zone, error) {
	zone := decodeZone(wire)
	zone.Capabilities = zoneCapabilities(wire)
	if zone.Capabilities.DNSSEC.Inspect {
		status, err := c.readDNSSEC(ctx, wire.ID)
		if err != nil {
			if ctx.Err() != nil {
				return connector.Zone{}, err
			}
			zone.DNSSECUnavailable = true
			zone.RecordInventoryIncomplete = true
		} else {
			zone.DNSSEC = &status.Enabled
			zone.DNSSECDetails = &status
			var keys []string
			for _, key := range status.Keys {
				if key.Published && key.DNSKEY != "" {
					keys = append(keys, key.DNSKEY)
				}
			}
			if len(keys) > 0 {
				zone.PublishedRRsets = []connector.PublishedRRset{{Name: zone.Name, Type: "DNSKEY", Records: keys}}
			}
		}
	}
	if err := c.readApexRecords(ctx, &zone); err != nil {
		if ctx.Err() != nil {
			return connector.Zone{}, err
		}
		zone.RecordInventoryIncomplete = zone.RecordInventoryIncomplete || zone.Capabilities.ViewSOA
	}
	return zone, nil
}

func (c *Client) CheckZoneExists(ctx context.Context, id string) error {
	_, err := c.readZone(ctx, id)
	if errors.Is(err, connector.ErrUnsupported) {
		return connector.ErrNotFound
	}
	return err
}

func (c *Client) GetZoneMetadata(ctx context.Context, id string) (connector.ZoneMetadata, error) {
	wire, err := c.readZone(ctx, id)
	if err != nil {
		return connector.ZoneMetadata{}, err
	}
	return c.inventoryZoneMetadata(ctx, wire)
}

func (c *Client) readZone(ctx context.Context, id string) (zoneWire, error) {
	if err := validateZoneID(id); err != nil {
		return zoneWire{}, err
	}
	var wire zoneWire
	if _, err := c.request(ctx, http.MethodGet, []string{"zones", id}, nil, nil, &wire); err != nil {
		return zoneWire{}, err
	}
	return wire, c.validateZone(wire, id)
}

func (c *Client) validateZone(wire zoneWire, expectedID string) error {
	if !validID(wire.ID) || expectedID != "" && wire.ID != expectedID ||
		!validID(wire.Account.ID) || !validZoneName(strings.TrimSuffix(wire.Name, ".")) {
		return &connector.Error{Kind: connector.ErrMalformed, Code: "malformed_zone"}
	}
	if wire.Account.ID != c.accountID {
		return &connector.Error{Kind: connector.ErrNotFound, Code: "zone_outside_account"}
	}
	switch wire.Type {
	case zoneKindFull, zoneKindPartial, zoneKindInternal:
		return nil
	default:
		return &connector.Error{Kind: connector.ErrUnsupported, Code: "unsupported_zone_kind"}
	}
}

func (c *Client) inventoryZoneMetadata(ctx context.Context, wire zoneWire) (connector.ZoneMetadata, error) {
	metadata := zoneMetadata(wire)
	if dnssecCapabilities(wire.Type).Inspect {
		status, err := c.readDNSSEC(ctx, wire.ID)
		if err != nil {
			if ctx.Err() != nil {
				return connector.ZoneMetadata{}, err
			}
			metadata.DNSSECUnavailable = true
		} else {
			metadata.DNSSEC = &status.Enabled
		}
	}
	return metadata, nil
}

func zoneMetadata(wire zoneWire) connector.ZoneMetadata {
	return connector.ZoneMetadata{
		ID: wire.ID, Name: strings.TrimSuffix(wire.Name, ".") + ".", Kind: wire.Type,
		DeleteZone: true,
	}
}

func decodeZone(wire zoneWire) connector.Zone {
	metadata := zoneMetadata(wire)
	return connector.Zone{ID: metadata.ID, Name: metadata.Name, Kind: metadata.Kind}
}

func zonePageQuery(input connector.PageInput) (url.Values, int, error) {
	if input.Limit <= 0 {
		return nil, 0, invalidPage()
	}
	size := max(minZonePageSize, min(input.Limit, maxZonePageSize))
	page, offset := 1, 0
	if input.Cursor != "" {
		pageAndSize, position, hasOffset := strings.Cut(input.Cursor, "/")
		number, pageSize, hasSize := strings.Cut(pageAndSize, ":")
		var pageErr, sizeErr, offsetErr error
		page, pageErr = strconv.Atoi(number)
		size, sizeErr = strconv.Atoi(pageSize)
		offset, offsetErr = strconv.Atoi(position)
		if !hasOffset || !hasSize || pageErr != nil || sizeErr != nil || offsetErr != nil ||
			page < 1 || size < minZonePageSize || size > maxZonePageSize || offset < 0 || offset >= size {
			return nil, 0, invalidPage()
		}
	}
	return url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(size)}}, offset, nil
}

func zoneCursor(page, size string, offset int) string {
	return page + ":" + size + "/" + strconv.Itoa(offset)
}

func nextZonePage(info pageInfo, query url.Values, count int) string {
	page, _ := strconv.Atoi(query.Get("page"))
	size, _ := strconv.Atoi(query.Get("per_page"))
	hasMore := count >= size
	if info.TotalPages > 0 {
		hasMore = page < info.TotalPages
	}
	if count == 0 || !hasMore || page == math.MaxInt {
		return ""
	}
	return strconv.Itoa(page + 1)
}

func validateZoneID(value string) error {
	if !validID(value) {
		return &connector.Error{Kind: connector.ErrValidation, Code: "invalid_zone_id"}
	}
	return nil
}

func validZoneName(value string) bool {
	if len(value) > 253 {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-", r) {
				return false
			}
		}
	}
	return true
}

var _ connector.ZoneReader = (*Client)(nil)
