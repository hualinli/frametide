.PHONY: dev init up migrate run down test test-redis smoke monitor monitor-down

dev: migrate
	@$(MAKE) run

init: .env

.env:
	@umask 077; pw=$$(openssl rand -hex 24) && printf 'FT_DEV_PASSWORD=%s\n' "$$pw" > "$@"

up: init
	docker compose up -d --wait postgres redis

migrate: up
	COPYFILE_DISABLE=1 tar -C db/migrations -cf - . | docker compose run -T --rm --no-deps migrate

run: init
	@set -a; . ./.env; set +a; exec go run ./cmd/api

down:
	docker compose --profile monitor down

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
