FROM node:22.21.1-bookworm-slim

RUN npm install --prefix /opt/cfpanel-tools --omit=dev --no-audit --no-fund wrangler@4.171.1 ignore@7.0.5 \
    && npm cache clean --force
COPY build.mjs /opt/cfpanel-tools/build.mjs
COPY assets.mjs /opt/cfpanel-tools/assets.mjs
LABEL io.cfpanel.wrangler="4.171.1"
USER 1000:1000
WORKDIR /work
ENTRYPOINT []
