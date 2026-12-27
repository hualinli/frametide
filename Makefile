.PHONY: dev init up migrate run down test test-redis smoke monitor monitor-down kafka kafka-down kafka-smoke media-up worker interaction-worker feed-up relay feed-worker watch-up watch-worker

dev: migrate media-up feed-up watch-up comment-up
	@./scripts/dev.sh

init: .env

.env:
	@umask 077; pw=$$(openssl rand -hex 24) && printf 'FT_DEV_PASSWORD=%s\n' "$$pw" > "$@"

up: init
	docker compose up -d --wait postgres redis redis-cache

migrate: up
	COPYFILE_DISABLE=1 tar -C db/migrations -cf - . | docker compose run -T --rm --no-deps migrate

run: init
	@set -a; . ./.env; set +a; exec go run ./cmd/api

down:
	docker compose --profile monitor --profile kafka down

kafka: init
	docker compose --profile kafka up -d --wait --wait-timeout 90 kafka

kafka-down:
	docker compose --profile kafka stop kafka

kafka-smoke: kafka
	docker compose --profile kafka exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server kafka:29092 --create --if-not-exists --topic frametide.smoke \
		--partitions 1 --replication-factor 1 --config retention.ms=3600000
	FT_TEST_KAFKA_BROKER=127.0.0.1:9092 go test -v -count=1 -run '^TestKafkaBacklog$$' ./integration

monitor: init
	docker compose --profile monitor up -d --wait prometheus grafana

monitor-down:
	docker compose --profile monitor stop grafana prometheus

test:
	go test ./...

test-redis: up
	@. ./.env; FT_TEST_REDIS_URL="redis://default:$$FT_DEV_PASSWORD@127.0.0.1:16379/0" go test -race -count=1 ./internal/auth

smoke:
	./scripts/smoke-auth.sh

media-up: kafka
	docker compose up -d --wait rustfs
	@image=$$(cat internal/platform/probe/image.txt); \
		docker image inspect "$$image" >/dev/null 2>&1 || docker pull "$$image"
	docker compose --profile kafka exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server kafka:29092 --create --if-not-exists --topic frametide.media.jobs \
		--partitions 3 --replication-factor 1

worker: init
	@set -a; . ./.env; set +a; exec go run ./cmd/media-worker

.PHONY: comment-like-worker
comment-like-worker: init
	@set -a; . ./.env; set +a; exec go run ./cmd/interaction-worker --target=comment

interaction-worker: init
	@set -a; . ./.env; set +a; exec go run ./cmd/interaction-worker

feed-up: kafka
	@docker compose --profile kafka exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server kafka:29092 --create --if-not-exists --topic frametide.video.public \
		--partitions 3 --replication-factor 1

relay: init
	@set -a; . ./.env; set +a; exec go run ./cmd/relay

feed-worker: init
	@set -a; . ./.env; set +a; exec go run ./cmd/feed-worker

watch-up: kafka
	@docker compose --profile kafka exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server kafka:29092 --create --if-not-exists --topic frametide.watch.v1 \
		--partitions 6 --replication-factor 1 --config retention.ms=604800000

watch-worker: init
	@set -a; . ./.env; set +a; exec go run ./cmd/watch-worker

.PHONY: comment-up comment-cleaner
comment-up: kafka
	@docker compose --profile kafka exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server kafka:29092 --create --if-not-exists --topic frametide.comment.deleted \
		--partitions 3 --replication-factor 1

comment-cleaner: init
	@set -a; . ./.env; set +a; exec go run ./cmd/comment-cleaner

SCALE ?= small
.PHONY: bench-up bench-down bench-seed bench-inspect bench-verify
bench-up bench-down bench-seed bench-inspect bench-verify:
	@SCALE=$(SCALE) bash scripts/bench.sh $(@:bench-%=%)

.PHONY: bench-run bench-profile
bench-run:
	@SCALE=$(SCALE) bash scripts/bench.sh run $(ARGS)
bench-profile:
	@SCALE=$(SCALE) bash scripts/bench.sh suite scripts/bench-profile.sh

.PHONY: bench-report
bench-report:
	@python3 scripts/bench-report.py ".bench/$(SCALE)/results"

.PHONY: bench-media
bench-media:
	@SCALE=$(SCALE) bash scripts/bench.sh media

.PHONY: bench-extra
bench-extra:
	@SCALE=$(SCALE) bash scripts/bench.sh suite scripts/bench-extra.sh
