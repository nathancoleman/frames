# Starts from an empty image, so the server doesn't need to download anything.
FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY frames /frames
ENTRYPOINT ["/frames"]
