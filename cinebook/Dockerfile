# One image: the Go API, which also serves the built React frontend (STATIC_DIR).
# Build from this folder:  docker build -t cinebook .

FROM node:22-alpine AS web
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS api
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
# timetzdata embeds the zone database, so TZ works in the distroless image.
RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata -ldflags="-s -w" -o /out/cinebook .

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=api /out/cinebook /app/cinebook
COPY --from=web /src/dist /app/public
# Show dates are in server-local time. Override DATABASE_URL, RAZORPAY_*,
# COOKIE_SECURE etc. at run time; never bake secrets into the image.
ENV STATIC_DIR=/app/public \
    PORT=8080 \
    TZ=Asia/Kolkata
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/app/cinebook"]
