# Docker logs viewer

A simple website to allow reading `docker logs` externally (thus, not providing box access to everyone).
You must provide authentication and a whitelist of allowed container names (seperated by a comma).

This by default streams logs to the browser and follows them, but you can optionally specify `follow=f` as a query parameter to disable real time streaming.
There is also `amount` which allows you to specify the amount of logs you want to tail (defaults to 500), cannot be more than 10,000

## TODO
- CI/CD is not setup currently.

## Running
```bash
docker build . -t log_viewer:latest
docker run -d \
    --restart=unless-stopped \
    --name logs_viewer \
    -v /var/run/docker.sock:/var/run/docker.sock \
    -e AUTH_USERNAME=ego
    -e AUTH_PASSWORD=hunter2 \ 
    -e CONTAINER_WHITELIST=csgo-surf-dev,csgo-ttt-dev \
    -p 5555:80 \
    log_viewer:latest
```

