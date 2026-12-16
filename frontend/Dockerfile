# Build context: repository root (needs frontend/, game-types/, scripts/).
FROM node:22-alpine AS build

WORKDIR /src/frontend

COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY frontend/ ./
COPY game-types /src/game-types
COPY scripts /src/scripts

# Generates src/generated/game-types.ts from game-types/*/manifest.json, type-checks and builds.
RUN npm run build

FROM nginx:1.27-alpine

COPY deploy/nginx/default.conf.template /etc/nginx/mg/default.conf.template
COPY deploy/nginx/40-mg-config.sh /docker-entrypoint.d/40-mg-config.sh
RUN chmod +x /docker-entrypoint.d/40-mg-config.sh
COPY --from=build /src/frontend/dist /usr/share/nginx/html

EXPOSE 80

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
    CMD wget -q -O - http://127.0.0.1/healthz || exit 1

CMD ["nginx", "-g", "daemon off;"]
