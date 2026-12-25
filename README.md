# Izena Cloudflare connector

A WASI connector for Cloudflare DNS. It manages zones, individual DNS records,
and DNSSEC. Eligible A, AAAA, and CNAME records support Cloudflare proxying.

Use a Cloudflare account ID and an API token scoped to the zones you want to
manage. Grant Zone Read and DNS Read for inspection, DNS Write for record and
DNSSEC changes, and Zone Write for zone changes. Before changing a zone's
setup type, prepare the DNS migration described by Cloudflare for
[Full to Partial](https://developers.cloudflare.com/dns/zone-setups/conversions/convert-full-to-partial/)
or [Partial to Full](https://developers.cloudflare.com/dns/zone-setups/conversions/convert-partial-to-full/).

The connector recommends 3 requests per second with a burst of 6, shared
across connections to the Cloudflare API. Other clients can also use the
[shared quota](https://developers.cloudflare.com/fundamentals/api/reference/limits/).

## Development

```sh
make test
make test-integration-fixtures
make build
```

`make build` writes the Wasm artifact and its `.sha256` file. Run
`make artifact-path` for the artifact path and `make help` for other commands.

The integration fixtures use a loopback HTTP server. For an optional live
check, set `IZENA_CLOUDFLARE_API_TOKEN`, `IZENA_CLOUDFLARE_ACCOUNT_ID` and
`IZENA_CLOUDFLARE_ZONE` for a dedicated test zone and run
`make test-integration-live`. This creates a full zone if missing and leaves
it in the account. It creates two A records at a random owner, updates and
deletes one by ID, and cleans up the test records. CI uses the local fixture.

## License

[Apache License 2.0](LICENSE)
