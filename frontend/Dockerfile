FROM swaggerapi/swagger-ui:v5.30.2 AS swagger

FROM node:24-alpine AS build
WORKDIR /app
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/index.html frontend/tsconfig.json ./
COPY frontend/src/ src/
COPY frontend/public/ public/
RUN npm run typecheck && npm run build

FROM alpine:3.23
COPY --from=build /app/dist/ /site/
COPY --from=swagger /usr/share/nginx/html/swagger-ui.css /usr/share/nginx/html/swagger-ui-bundle.js /site/docs/
CMD ["sh", "-ec", "find /publish -mindepth 1 -maxdepth 1 -exec rm -rf {} + && cp -a /site/. /publish/"]
