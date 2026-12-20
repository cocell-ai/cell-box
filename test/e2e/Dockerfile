FROM alpine:3.21
ARG TOOL_VERSION=tool-v1
ARG WORKSPACE=/home/agent/workspace
ENV COUNTER_MARKER_PATH=${WORKSPACE}/marker
WORKDIR ${WORKSPACE}
COPY server /server
RUN printf '#!/bin/sh\nprintf "%%s\\n" "%s"\n' "$TOOL_VERSION" > /usr/local/bin/cellbox-e2e-tool \
    && chmod 0755 /usr/local/bin/cellbox-e2e-tool
ENTRYPOINT ["/server"]
