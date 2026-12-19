# The build context contains only the three native Linux executables.
FROM curlimages/curl:8.17.0@sha256:935d9100e9ba842cdb060de42472c7ca90cfe9a7c96e4dacb55e79e560b3ff40

USER root
COPY --chmod=0755 tmt tmt-colab tmt-remote /usr/local/bin/
# Docker copies the private child directory into a new named volume.
ENV HOME=/var/lib/tmt/data TMT_HOME=/var/lib/tmt/data TMT_EXECUTABLE=/usr/local/bin/tmt
RUN mkdir -p "$TMT_HOME" && chmod 0700 "$TMT_HOME" && chown 10001:10001 "$TMT_HOME"
VOLUME ["/var/lib/tmt"]
USER 10001:10001
WORKDIR /var/lib/tmt/data

# Ask the running owner to read its catalog. Never put page metadata in health logs.
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["curl", "--disable", "--noproxy", "*", "--silent", "--fail", "--max-time", "4", "--output", "/dev/null", "--unix-socket", "/var/lib/tmt/data/colab/door.sock", "--data", "", "http://localhost/.tmt/colab/local/page-list"]
ENTRYPOINT ["/usr/local/bin/tmt-colab", "serve", "--foreground", "--no-open", "--json"]
