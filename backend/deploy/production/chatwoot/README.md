# Chatwoot

The production stack has its own PostgreSQL, Redis and attachment volumes. Only the web service joins the existing Nginx network. Operators sign in at `https://chatwoot.travelig.vip/app/login`. Visitors open `https://chatwoot.travelig.vip/contact.html`.

Run Docker Compose from this directory with `--env-file /etc/liveclaw/chatwoot.env`. Keep the six required environment values in that root-only file. Generate a 64-byte random hex value for `CW_SECRET_KEY_BASE` and independent 32-byte random hex values for the other five keys listed in the Compose file. Preserve these keys with database and attachment backups.

For a fresh installation, pull the pinned images with `docker compose --env-file /etc/liveclaw/chatwoot.env pull --ignore-buildable` and build the visitor theme with `docker compose --env-file /etc/liveclaw/chatwoot.env build cw-web`. Start `cw-db` and `cw-cache`, and run `docker compose --env-file /etc/liveclaw/chatwoot.env run --rm --no-deps cw-web bundle exec rails db:chatwoot_prepare`. Then run the following in this directory, providing the initial login from a private file, before starting the web and worker services and enabling the Nginx host.

```sh
docker compose --env-file /etc/liveclaw/chatwoot.env run --rm --no-deps -T \
  -v "$PWD/bootstrap.rb:/tmp/chatwoot-bootstrap.rb:ro" cw-web \
  bundle exec rails runner /tmp/chatwoot-bootstrap.rb < /root/.liveclaw-secrets/chatwoot-admin.json
docker compose --env-file /etc/liveclaw/chatwoot.env up -d --wait
```

Self-service signup is disabled. The website token in the visitor page is public and identifies the inbox. Before upgrades, back up PostgreSQL, the attachments volume, and the environment file. Re-run `db:chatwoot_prepare` with the new image before starting web and worker processes.
