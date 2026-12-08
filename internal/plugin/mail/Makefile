# The mail plugin's daemon, for development. Run beside the repository's
# make serve PLUGINS=mail (or all), which asks it at the socket.
ROOT := ../../..

.PHONY: serve

serve: ## Build sshtash-mail and run it at the repository's root, with sshtash-mail.dev.toml
	$(MAKE) -C $(ROOT) mail-daemon
	cd $(ROOT) && mkdir -p .temp && bin/sshtash-mail --config internal/plugin/mail/sshtash-mail.dev.toml
