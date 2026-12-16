ARG CHATWOOT_IMAGE
FROM ${CHATWOOT_IMAGE}

COPY contact.html visitor-v1.css visitor-beach.jpg /app/public/

RUN set -eu; \
    template=/app/app/views/widgets/show.html.erb; \
    sed -i '/<\/head>/i\    <link rel="stylesheet" href="/visitor-v1.css?v=93a9a730">' "$template"; \
    sed -i '/<div id="app"/i\    <aside class="age-notice" lang="zh-CN">仅限年满 18 周岁的成年人使用</aside>' "$template"; \
    grep -q 'visitor-v1.css' "$template"; \
    grep -q 'class="age-notice"' "$template"
