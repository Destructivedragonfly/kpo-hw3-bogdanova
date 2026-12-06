FROM golang:1.24-alpine AS build
ARG SERVICE
WORKDIR /src

COPY go.mod ./
COPY shared ./shared
COPY ${SERVICE} ./${SERVICE}
RUN CGO_ENABLED=0 go build -o /app ./${SERVICE}

FROM alpine:3.20
COPY --from=build /app /app
ENTRYPOINT ["/app"]
