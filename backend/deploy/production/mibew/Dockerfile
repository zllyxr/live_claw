FROM debian:bookworm-slim

RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      apache2 libapache2-mod-php8.2 php8.2-cli php8.2-mysql php8.2-gd \
      php8.2-curl php8.2-mbstring php8.2-xml ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /var/www/html
RUN curl -fsSL --retry 3 https://download.mibew.org/mibew/core/3.6.0/mibew-3.6.0.tar.gz -o /tmp/core.tgz \
    && echo 'b9c035ca9c175c8b2ad090889c33651a1af12298aa22a2f42ffb0067052c4d68  /tmp/core.tgz' | sha256sum -c - \
    && tar -xzf /tmp/core.tgz --strip-components=1 \
    && curl -fsSL --retry 3 https://download.mibew.org/mibew/i18n/zh-cn/3.6.0/mibew-i18n-zh-cn-3.6.0-20230530.tar.gz -o /tmp/zh.tgz \
    && echo '42557709f852076af040d052f81321119bb203fabe6df414741c67929fea78b1  /tmp/zh.tgz' | sha256sum -c - \
    && tar -xzf /tmp/zh.tgz -C locales \
    && rm -f /tmp/core.tgz /tmp/zh.tgz install.php index.html \
    && chown -R www-data:www-data cache files/avatar \
    && a2enmod rewrite \
    && a2disconf other-vhosts-access-log

COPY apache.conf /etc/apache2/sites-available/000-default.conf
COPY install-cli.php /usr/local/share/mibew/install-cli.php
CMD ["apache2ctl", "-D", "FOREGROUND"]
