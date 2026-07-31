# Static build served by nginx (design doc §7: Pi + Cloudflare Tunnel +
# GitHub Actions -> Watchtower). No Node runtime in the final image.
#
# VITE_PB_URL is a Vite env var — it's compiled INTO the JS bundle at build
# time, not read at container startup. Changing it means rebuilding this
# image (`docker compose build`), not just restarting the container.

FROM node:22-alpine AS build
WORKDIR /app

COPY package.json package-lock.json ./
RUN npm ci

COPY . .

ARG VITE_PB_URL
ENV VITE_PB_URL=${VITE_PB_URL}
RUN npm run build

FROM nginx:1.27-alpine AS runtime
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html

EXPOSE 80
