FROM node:24-bookworm-slim AS console
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY docs/reference/api /src/docs/reference/api
COPY docs/reference/examples /src/docs/reference/examples
COPY docs/studio/contracts /src/docs/studio/contracts
COPY web ./
RUN npm run build

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY pyproject.toml ./
COPY scripts/build-readyrec.sh scripts/
COPY cmd/readyrec/ cmd/readyrec/
COPY docs/reference/ docs/reference/
COPY internal/ internal/
COPY warehouse/spark/ warehouse/spark/
COPY web/embed.go web/
COPY --from=console /src/web/dist web/dist/
RUN mkdir -p /out && bash scripts/build-readyrec.sh /out/readyrec

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl openssh-client \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home --home-dir /data studio \
    && chmod 0700 /data
COPY --from=build /out/ /usr/local/bin/
USER studio
WORKDIR /data
EXPOSE 8765
ENTRYPOINT ["readyrec"]
CMD ["-container", "-port", "8765"]
