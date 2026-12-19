.PHONY: test vet build deploy app dmg doctor all

PATH := /opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:$(PATH)
export PATH
GO := $(shell PATH="$(PATH)" command -v go || echo go)

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

build:
	./scripts/build-agentmesh.sh

deploy: build
	mv ~/.local/state/agentmesh/bin/agentmesh.next ~/.local/state/agentmesh/bin/agentmesh
	launchctl kickstart -k gui/$$(id -u)/local.zhuanz.agentmesh

app:
	pkill -x AgentMeshApp || true
	./macapp/build-macos-app.sh

dmg:
	./scripts/build-dmg.sh

doctor:
	python3 scripts/agentmesh-doctor.py --stdio --agents

all: deploy app doctor
