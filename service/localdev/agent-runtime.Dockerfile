# Build with an empty context, never send the workspace or user files.
FROM debian:bookworm-slim
# Same dependencies and pinned PDF reader as .github/workflows/agent-*.yml.
RUN export DEBIAN_FRONTEND=noninteractive && \
    apt-get -o Acquire::Retries=3 update -qq && \
    apt-get -o Acquire::Retries=3 install -y --no-install-recommends \
        ca-certificates ghostscript fonts-urw-base35 util-linux poppler-utils poppler-data \
        python3-reportlab python3-pil python3-pip fonts-wqy-zenhei ffmpeg && \
    echo 'pypdf==6.13.2 --hash=sha256:6eeb9e57693f29d41bd01255d02660cbbb41fd7fc818a982677389a35e4f2083' >/tmp/reader.txt && \
    python3 -m pip install --disable-pip-version-check --no-cache-dir --target /opt/reader \
        --require-hashes --only-binary=:all: -r /tmp/reader.txt && \
    PYTHONPATH=/opt/reader python3 -B -c 'import reportlab, PIL, pypdf' && \
    install -d -m 700 /opt/agent/fonts /opt/agent/packets /opt/agent/assets /opt/agent/books
ENV PYTHONPATH=/opt/reader PYTHONDONTWRITEBYTECODE=1
WORKDIR /opt/service
