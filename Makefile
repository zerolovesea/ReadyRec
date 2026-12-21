SHELL := /bin/bash
GO_PACKAGES := ./warehouse/spark ./cmd/... ./internal/... ./web ./docs/reference ./docs/reference/models

.PHONY: build studio console check browser tools worker references public graph-check graph-local graph-models

studio tools: build

build: console
	mkdir -p dist
	bash scripts/build-readyrec.sh dist/readyrec

console:
	cd web && npm ci --no-audit --no-fund && npm run build

check: console
	cd web && npm test
	test -z "$$(gofmt -l cmd internal warehouse/spark/*.go web/*.go docs/reference/assets.go docs/reference/models/embed.go)"
	for file in scripts/*.sh scripts/*.command scripts/yarn/*.sh internal/studio/graph/*.sh internal/sink/test_sql.sh; do bash -n "$$file" || exit 1; done
	go mod verify
	go vet $(GO_PACKAGES)
	go test -race -count=1 $(GO_PACKAGES)

graph-check:
	python3 -B scripts/test_graph_evidence.py
	python3 -B scripts/test_verify_graph_hive.py
	go test -count=1 ./internal/studio/graph

graph-models:
	bash scripts/test-spark-models.sh

graph-local: worker
	RR_STUDIO_SPARK_LOCAL=1 go test -count=1 -run '^TestSpark' ./internal/studio/data
	bash scripts/check-graph-readback-local.sh
	bash scripts/check-studio-spark-local.sh

browser: console
	node web/template-browser.mjs
	cd web && go test -tags browser -count=1 -run '^TestConsole$$' -v .

worker:
	mkdir -p dist
	bash scripts/build_spark.sh dist/readyrec-batch.jar

references:
	cd docs/reference && bash tests/check_standards.sh && python3.12 -B -m unittest discover -s tests -p 'test_*.py'

public:
	bash scripts/check_public.sh

.PHONY: package
package: build
	bash scripts/package.sh

.PHONY: package-yarn
package-yarn: console
	bash scripts/package_yarn.sh
