package internal

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/izenadns/izena-connector-interface/connector"
	"github.com/miekg/dns"
)

type dnssecWire struct {
	Presigned  *bool           `json:"dnssec_presigned"`
	Status     string          `json:"status"`
	ModifiedOn json.RawMessage `json:"modified_on,omitempty"`
	Algorithm  string          `json:"algorithm"`
	Flags      int             `json:"flags"`
	KeyTag     *int32          `json:"key_tag"`
	DS         string          `json:"ds"`
	PublicKey  string          `json:"public_key"`
}

type dnssecUpdateWire struct {
	Status string `json:"status"`
}

func (c *Client) SetDNSSEC(ctx context.Context, zoneID string, enabled bool) error {
	zone, err := c.readZone(ctx, zoneID)
	if err != nil {
		return err
	}
	if dnssecCapabilities(zone.Type).Signing != connector.SigningSupported {
		return connector.ErrUnsupported
	}
	return c.writeDNSSEC(ctx, zoneID, enabled)
}

func (c *Client) writeDNSSEC(ctx context.Context, zoneID string, enabled bool) error {
	status := "disabled"
	if enabled {
		status = "active"
	}
	_, err := c.request(ctx, http.MethodPatch, []string{"zones", zoneID, "dnssec"}, nil, dnssecUpdateWire{Status: status}, nil)
	return err
}

func (c *Client) GetDNSSEC(ctx context.Context, zoneID string) (connector.DNSSEC, error) {
	zone, err := c.readZone(ctx, zoneID)
	if err != nil {
		return connector.DNSSEC{}, err
	}
	if !dnssecCapabilities(zone.Type).Inspect {
		return connector.DNSSEC{}, connector.ErrUnsupported
	}
	return c.readDNSSEC(ctx, zoneID)
}

func (c *Client) readDNSSEC(ctx context.Context, zoneID string) (connector.DNSSEC, error) {
	var wire dnssecWire
	if _, err := c.request(ctx, http.MethodGet, []string{"zones", zoneID, "dnssec"}, nil, nil, &wire); err != nil {
		return connector.DNSSEC{}, err
	}
	return decodeDNSSEC(wire)
}

func decodeDNSSEC(wire dnssecWire) (connector.DNSSEC, error) {
	if wire.Presigned != nil && *wire.Presigned {
		// Presigned zones receive signatures from the primary. The local
		// signer's status cannot establish current serving or delegation.
		return connector.DNSSEC{Enabled: true}, nil
	}
	var result connector.DNSSEC
	active := true
	switch wire.Status {
	case "active", "pending":
		result.Enabled, result.Active = true, &active
		result.Delegated = new(wire.Status == "active")
	case "pending-disabled":
		result.Active = &active
		result.Delegated = new(true)
	case "disabled":
		// Cloudflare still signs until DNSSEC is deleted. An explicit null
		// identifies deleted or never-configured DNSSEC.
		if len(wire.ModifiedOn) > 0 {
			var modified *time.Time
			if err := json.Unmarshal(wire.ModifiedOn, &modified); err != nil {
				return connector.DNSSEC{}, &connector.Error{Kind: connector.ErrMalformed, Code: "invalid_dnssec_timestamp"}
			}
			active = modified != nil
			result.Active = &active
			result.Delegated = new(false)
			result.KeysComplete = modified == nil
		}
	case "error":
		return connector.DNSSEC{}, &connector.Error{Kind: connector.ErrUnavailable, Code: "dnssec_status_error"}
	default:
		return connector.DNSSEC{}, &connector.Error{Kind: connector.ErrMalformed, Code: "invalid_dnssec_status"}
	}
	if result.Active != nil && !*result.Active || wire.KeyTag == nil || *wire.KeyTag < 0 || *wire.KeyTag > 65535 {
		return result, nil
	}

	activeSigner := result.Active != nil && *result.Active
	key := connector.DNSSECKey{
		ID: int64(*wire.KeyTag), KeyType: "ksk", KeyTag: *wire.KeyTag,
		Active: activeSigner, Published: activeSigner && wire.PublicKey != "",
	}
	if algorithm, err := strconv.ParseUint(wire.Algorithm, 10, 8); err == nil {
		key.Algorithm = &wire.Algorithm
		if wire.PublicKey != "" && wire.Flags > 0 && wire.Flags <= 65535 {
			key.DNSKEY = fmt.Sprintf("%d 3 %d %s", wire.Flags, algorithm, wire.PublicKey)
		}
	}
	if ds := canonicalDS(wire.DS); ds != "" {
		key.DS = []string{ds}
	}
	if key.DNSKEY != "" || len(key.DS) != 0 {
		result.Keys = []connector.DNSSECKey{key}
	}
	return result, nil
}

func canonicalDS(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return ""
	}
	record, err := dns.NewRR(value)
	if err != nil {
		record, err = dns.NewRR(". 0 IN DS " + value)
	}
	ds, ok := record.(*dns.DS)
	if err != nil || !ok || ds.Hdr.Class != dns.ClassINET {
		return ""
	}
	digest, err := hex.DecodeString(ds.Digest)
	if err != nil || len(digest) == 0 {
		return ""
	}
	if ds.DigestType == dns.SHA1 && len(digest) != 20 ||
		ds.DigestType == dns.SHA256 && len(digest) != 32 ||
		ds.DigestType == dns.SHA384 && len(digest) != 48 {
		return ""
	}
	return strings.TrimPrefix(ds.String(), ds.Hdr.String())
}

var _ connector.DNSSECOperations = (*Client)(nil)
