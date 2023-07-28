FROM golang:alpine3.18 as builder

WORKDIR /app

COPY go.mod go.sum /app/
RUN go mod download

COPY main.go /app/
RUN go build main.go

FROM alpine

WORKDIR /app
COPY --from=builder /app/main .

CMD ["./main"]

