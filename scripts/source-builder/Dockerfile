FROM node:22.21.1-bookworm-slim

RUN npm install --prefix /opt/cfpanel-tools --omit=dev --no-audit --no-fund wrangler@4.171.1 \
    && npm cache clean --force
COPY build.mjs /opt/cfpanel-tools/build.mjs
LABEL io.cfpanel.wrangler="4.171.1"
USER 1000:1000
WORKDIR /work
ENTRYPOINT []
