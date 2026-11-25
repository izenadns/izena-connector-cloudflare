package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/izenadns/izena-connector-interface/abi"
	"github.com/izenadns/izena-connector-interface/connector"
	"github.com/miekg/dns"
)

func (c *Client) readApexRecords(ctx context.Context, zone *connector.Zone) error {
	// Cloudflare includes the apex SOA and assigned nameservers independently
	// of filters. Exclude stored NS records, which have their own inventory.
	query := url.Values{
		"name.exact":                {strings.TrimSuffix(zone.Name, ".")},
		"type":                      {"A"},
		"match":                     {"all"},
		"include_generated_records": {"true"},
	}
	response, err := c.exchange(ctx, abi.HTTPRequest{
		Method: http.MethodGet, Parts: []string{"zones", zone.ID, "dns_records", "export"},
		Query: query, Limit: 64 << 10, Headers: http.Header{"Accept": {"text/plain"}},
	})
	if err != nil {
		return err
	}
	if response.Status < http.StatusOK || response.Status >= http.StatusMultipleChoices {
		var envelope responseEnvelope
		_ = json.Unmarshal(response.Body, &envelope)
		return statusError(response.Status, envelope)
	}

	parser := dns.NewZoneParser(bytes.NewReader(response.Body), zone.Name, "")
	var soa *dns.SOA
	var nameservers []string
	var nsTTL *int64
	for record, ok := parser.Next(); ok; record, ok = parser.Next() {
		header := record.Header()
		if header.Class != dns.ClassINET || !strings.EqualFold(header.Name, zone.Name) {
			continue
		}
		switch value := record.(type) {
		case *dns.SOA:
			if soa == nil {
				soa = value
			}
		case *dns.NS:
			if len(nameservers) == 0 {
				nsTTL = new(int64(header.Ttl))
			} else if nsTTL != nil && *nsTTL != int64(header.Ttl) {
				nsTTL = nil
			}
			name := strings.ToLower(value.Ns)
			if !slices.Contains(nameservers, name) {
				nameservers = append(nameservers, name)
			}
		}
	}
	if soa != nil {
		content := fmt.Sprintf("%s %s %d %d %d %d %d",
			soa.Ns, soa.Mbox, soa.Serial, soa.Refresh, soa.Retry, soa.Expire, soa.Minttl)
		zone.PublishedRRsets = append(zone.PublishedRRsets, connector.PublishedRRset{
			Name: zone.Name, Type: "SOA", TTL: new(int64(soa.Hdr.Ttl)), Records: []string{content},
		})
		zone.Serial = new(int64(soa.Serial))
		zone.Capabilities.ViewSOA = true
	}
	if len(nameservers) > 0 {
		slices.Sort(nameservers)
		zone.PublishedRRsets = append(zone.PublishedRRsets, connector.PublishedRRset{
			Name: zone.Name, Type: "NS", TTL: nsTTL, Records: nameservers,
		})
	}
	if parser.Err() != nil || soa == nil && zone.Capabilities.ViewSOA {
		return &connector.Error{Kind: connector.ErrMalformed, StatusCode: response.Status, Code: "missing_or_invalid_soa"}
	}
	return nil
}
