# Build-tool image used by the lab and by `make docker-%` on hosts without GNU make.
GOLANG_IMAGE ?= golang:1.26.12-bookworm
COMPONENT    := logcompactprocessor
FUZZTIME     ?= 10m

.PHONY: test vet fuzz bench e2e lab-up lab-down check-vendor-neutral

## test: go vet, unit tests with the race detector, vendor-neutrality check
test: vet check-vendor-neutral
	cd $(COMPONENT) && go test -race -count=1 ./...

vet:
	cd $(COMPONENT) && go vet ./...

## fuzz: encode/decode round-trip fuzzing (FUZZTIME, default 10m)
fuzz:
	cd $(COMPONENT) && go test -run '^$$' -fuzz '^FuzzRoundTrip$$' -fuzztime $(FUZZTIME) .

## bench: Go benchmarks, then the lab volume measurement (needs Docker)
bench:
	cd $(COMPONENT) && go test -run '^$$' -bench . -benchmem -count 5 . | tee ../lab/results/go-bench.txt
	bash lab/scripts/bench.sh

## e2e: full end-to-end test against the lab (needs Docker)
e2e:
	bash lab/scripts/e2e.sh

lab-up:
	bash lab/scripts/up.sh

lab-down:
	docker compose -f lab/docker-compose.yaml down -v

## check-vendor-neutral: the component must not mention any vendor backend
check-vendor-neutral:
	@! grep -rniwE 'splunk|hec' $(COMPONENT) || (echo "vendor reference found in $(COMPONENT)" && exit 1)
