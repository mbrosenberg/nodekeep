# Packs the released binaries into an image, without a compiler. deploy/install.sh
# builds it on the host. deploy/Dockerfile.server builds from source instead.
FROM gcr.io/distroless/static-debian12:nonroot
COPY nodekeep-server nodekeepctl /usr/local/bin/
ENV NODEKEEP_LISTEN=:8080
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nodekeep-server"]
