MYSQL_VERSION ?= 8.0

.PHONY: run
run:
	bash ../run.sh "$(MYSQL_VERSION)" "$(SPEC_FILE)" "$(TEST_NAME)"
