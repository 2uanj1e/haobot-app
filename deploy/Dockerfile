FROM golang:1.25-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends libusb-1.0-0-dev pkg-config && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=https://proxy.golang.org,direct
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=1 go build -trimpath -ldflags "-X main.version=${VERSION}" -o /out/haobot-agent ./cmd/haobot-agent

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libusb-1.0-0 ca-certificates tzdata && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/haobot-agent /usr/local/bin/haobot-agent
ENV TZ=Asia/Shanghai HAOBOT_DATA=/data
VOLUME /data
EXPOSE 9081
ENTRYPOINT ["/usr/local/bin/haobot-agent"]
CMD ["serve", "-transport", "usb", "-listen", "0.0.0.0"]
