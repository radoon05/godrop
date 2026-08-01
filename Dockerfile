FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /godrop .

FROM alpine:3.22
RUN adduser -D -H -u 10001 app && mkdir /data && chown app:app /data
COPY --from=build /godrop /usr/local/bin/godrop
USER app
ENV PORT=8080 DATA_DIR=/data MAX_UPLOAD_MB=100
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["godrop"]
