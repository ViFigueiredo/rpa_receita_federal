FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -o /cnpj-pipeline ./cmd/cnpj-pipeline

FROM alpine:latest
RUN apk add --no-cache ca-certificates unzip curl
# ponytail: trocar para apk quando duckdb entrar no repositório
RUN curl -L https://github.com/duckdb/duckdb/releases/download/v1.2.2/duckdb_cli-linux-amd64.zip -o /tmp/duckdb.zip \
  && unzip /tmp/duckdb.zip -d /usr/local/bin \
  && chmod +x /usr/local/bin/duckdb \
  && rm /tmp/duckdb.zip
COPY --from=build /cnpj-pipeline /usr/local/bin/cnpj-pipeline
ENV DATA_DIR=/data/cnpj
# ponytail: local usa ./data/cnpj via env; prod usa /data/cnpj via -e DATA_DIR ou volume
VOLUME ["/data/cnpj"]
ENTRYPOINT ["cnpj-pipeline"]
CMD ["run"]
