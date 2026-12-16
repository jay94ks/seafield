# SPDX-License-Identifier: Apache-2.0
# Image that turns the built binaries into .deb files (dpkg-deb) and checks
# them with lintian. Only the .deb files leave it.
#   docker build -t sfc-pkg-deb packaging/deb
FROM ubuntu:24.04@sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b
RUN printf 'Acquire::Retries "5";\nAcquire::http::Timeout "30";\n' > /etc/apt/apt.conf.d/80-sfc-retries \
	&& for i in 1 2 3; do apt-get update && break; echo "apt-get update failed (try $i)" >&2; sleep 10; done \
	&& apt-get install -y --no-install-recommends dpkg-dev git lintian python3 \
	&& rm -rf /var/lib/apt/lists/*
