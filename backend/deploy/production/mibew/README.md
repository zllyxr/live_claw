# Mibew Messenger

The `mibew` Compose profile runs the Chinese operator console and visitor chat on
`mibew.travelig.vip`. It needs one dedicated MySQL database and a user with
privileges on that database. Keep its password and the operator password outside Git.

For an initial installation, copy the release's `configs/default_config.yml`
to `/etc/liveclaw/mibew/config.yml` on the Docker host. Set the database host
to `mysql`, fill in the database name, user and password, and set both
`default_locale` and `home_locale` to `zh-cn`. Allow the container's
`www-data` group (GID 33) to read this file. Set `COMPOSE_PROFILES=mibew`
in the project's production environment to enable the services.

With the production Compose file and environment selected, build `mibew`, then
run the initializer against the empty database before publishing the host:

```sh
docker compose run --rm -T --no-deps --user www-data mibew php /usr/local/share/mibew/install-cli.php < /protected/initial-admin-password
docker compose up -d mibew mibew-cron
```

The initializer imports the bundled translations and sets the password for
`admin`. Subsequent deployments reuse the database and avatar volume. Back up
both along with the private configuration. The operator login is
`/operator/login` and the public visitor entry is `/chat`.
