# The EVS codec is 3GPP source that may not be passed on, nor may an image with
# it. It goes in only with --build-context evs=<its c-code directory>, see
# README, EVS.
FROM scratch AS evs

FROM golang:1.27-bookworm AS build
RUN printf 'Acquire::Retries "5";\nAcquire::http::Timeout "20";\n' > /etc/apt/apt.conf.d/80-retries && for i in 1 2 3; do timeout 90 apt-get update && break; done && apt-get install -y --no-install-recommends libusb-1.0-0-dev libopencore-amrnb-dev libopencore-amrwb-dev libvo-amrwbenc-dev libopus-dev pkg-config && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
ARG GOPROXY=https://proxy.golang.org,direct
RUN go mod download
COPY . .
COPY --from=evs / /evs/
RUN mkdir -p /out/lib && if [ -d /evs/lib_com ]; then sh internal/agent/media/evsshim/build.sh /evs /out/lib/libevsshim.so; fi
ARG VERSION=dev
RUN if [ -d /evs/lib_com ]; then tags=evs; fi; CGO_ENABLED=1 CGO_LDFLAGS="-L/out/lib" go build -trimpath -tags "${tags:-}" -ldflags "-X main.version=${VERSION}" -o /out/haobot-agent ./cmd/haobot-agent

FROM debian:bookworm-slim
RUN printf 'Acquire::Retries "5";\nAcquire::http::Timeout "20";\n' > /etc/apt/apt.conf.d/80-retries && for i in 1 2 3; do timeout 90 apt-get update && break; done && apt-get install -y --no-install-recommends libusb-1.0-0 libopencore-amrnb0 libopencore-amrwb0 libvo-amrwbenc0 libopus0 ca-certificates tzdata && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/haobot-agent /usr/local/bin/haobot-agent
COPY --from=build /out/lib/ /usr/local/lib/
RUN ldconfig
ENV TZ=Asia/Shanghai HAOBOT_DATA=/data
VOLUME /data
EXPOSE 9081
ENTRYPOINT ["/usr/local/bin/haobot-agent"]
CMD ["serve", "-transport", "usb", "-listen", "0.0.0.0"]
