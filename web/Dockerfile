# The console as an nginx image. WARD_ISSUER is ward's issuer, where
# operators sign in, TILL_CONSOLE_APP the ID of the console's app there,
# which is admin.console_app in till's configuration, and TILL_SERVER where
# till's admin API is: an address, or / for the console's own origin behind
# one reverse proxy. Build from this directory:
#
#	docker build -t till-console .
#	docker run -p 8080:80 -e WARD_ISSUER=https://auth.example.com \
#	  -e TILL_CONSOLE_APP=... -e TILL_SERVER=https://till-admin.example.com till-console
FROM node:24-alpine AS build
WORKDIR /src
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY patches ./patches
RUN pnpm install --frozen-lockfile
COPY . .
RUN pnpm build

FROM nginx:1.29-alpine
COPY deploy/nginx.conf.template /etc/nginx/templates/default.conf.template
COPY deploy/config.envsh /docker-entrypoint.d/10-till-config.envsh
COPY --from=build /src/dist /usr/share/nginx/html
