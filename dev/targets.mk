.PHONY: test-integration-live

test-integration-live: ## Exercise a dedicated Cloudflare test zone with real DNS writes.
	@go test -count=1 -tags=integration,live ./internal -run '^TestCloudflareLiveRecordLifecycle$$'
