FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/swing-lab .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /out/swing-lab /usr/local/bin/swing-lab
EXPOSE 8080
ENTRYPOINT ["swing-lab", "-addr", ":8080"]
