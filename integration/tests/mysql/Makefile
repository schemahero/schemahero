SHELL := /bin/bash

export IMAGE
export GO111MODULE=on

MYSQL_VERSIONS := 8.0.45 8.4.8 9.5.0

.PHONY: run
run: $(MYSQL_VERSIONS)

.PHONY: build-mysql-plugin
build-mysql-plugin:
	@echo "Building mysql plugin..."
	@mkdir -p $(HOME)/.schemahero/plugins
	@cd ../../../plugins/mysql && go build -o $(HOME)/.schemahero/plugins/schemahero-mysql .

.PHONY: $(MYSQL_VERSIONS)
$(MYSQL_VERSIONS): export MYSQL_VERSION = $@
$(MYSQL_VERSIONS): build-mysql-plugin
	$(MAKE) -C json run
	$(MAKE) -C not-null-with-default run
	$(MAKE) -C seed-nullable-text run
	$(MAKE) -C seed-data-without-schema run
	$(MAKE) -C medium-blob run
	$(MAKE) -C decimal run
	$(MAKE) -C medium-text run
	$(MAKE) -C column-set-default run
	$(MAKE) -C column-unset-default run
	$(MAKE) -C column-on-update run
	$(MAKE) -C create-table run
	$(MAKE) -C foreign-key-create run
	$(MAKE) -C foreign-key-action run
	$(MAKE) -C foreign-key-drop run
	$(MAKE) -C foreign-key-alter run
	$(MAKE) -C not-null run
	$(MAKE) -C index-create run
	$(MAKE) -C index-add run
	$(MAKE) -C index-drop-add run
	$(MAKE) -C primary-key-add run
	$(MAKE) -C primary-key-drop run
	$(MAKE) -C primary-key-change run
	$(MAKE) -C auto-increment-create run
	$(MAKE) -C auto-increment-add run
	$(MAKE) -C auto-increment-drop run
	$(MAKE) -C add-collation run
	$(MAKE) -C remove-charset run
	$(MAKE) -C add-charset run
	$(MAKE) -C create-with-charset run
	$(MAKE) -C no-modify-charset run
	$(MAKE) -C basic-seed run
	$(MAKE) -C seed-with-many-rows run
	$(MAKE) -C multiline-seed run
	$(MAKE) -C multi-column-index run
	$(MAKE) -C primary-key-keep run
	$(MAKE) -C unchanged-charset run

.PHONY: build
build: docker-build
	docker push $(IMAGE)

.PHONY: docker-build
docker-build:
	docker build -t $(IMAGE) -f ../Dockerfile.multiarch --target --schemahero ..
	@echo "export IMAGE=$(IMAGE)"
