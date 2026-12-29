FROM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /museum .

# PostgreSQL and Perl are part of the exhibits: some outages need a real database or a real pattern engine.
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends postgresql perl-base \
 && useradd --create-home visitor
COPY --from=build /museum /usr/local/bin/museum
USER visitor
WORKDIR /home/visitor
ENTRYPOINT ["museum"]
