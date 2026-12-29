FROM golang:1.23-bookworm@sha256:167053a2bb901972bf2c1611f8f52c44d5fe7e762e5cab213708d82c421614db AS build
ENV CGO_ENABLED=0 GOFLAGS=-mod=vendor GOTOOLCHAIN=local
WORKDIR /build
COPY services/ /build/
RUN go build -trimpath -ldflags="-s -w" -o /out/triaged ./cmd/triaged \
 && go build -trimpath -ldflags="-s -w" -o /out/medsd ./cmd/medsd \
 && go build -trimpath -ldflags="-s -w" -o /out/cutoverd ./cmd/cutoverd

FROM golang:1.23-bookworm@sha256:167053a2bb901972bf2c1611f8f52c44d5fe7e762e5cab213708d82c421614db
ENV TZ=UTC
RUN useradd --system --uid 10001 --create-home resus && mkdir -p /app && chown -R resus:resus /app
COPY --from=build /out/ /app/
USER 10001
WORKDIR /app
CMD ["/app/triaged"]
