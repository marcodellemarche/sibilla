# A throwaway Ubuntu 24.04 server with systemd for scripts/box.sh. Not our
# product, it ships nowhere: what a fresh server has and the base lacks.
FROM ubuntu:24.04@sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		ca-certificates \
		curl \
		e2fsprogs \
		iproute2 \
		iptables \
		kmod \
		openssh-client \
		openssl \
		systemd \
		systemd-sysv \
	&& rm -rf /var/lib/apt/lists/*

# systemd stops on SIGRTMIN+3, which is what docker stop sends.
STOPSIGNAL SIGRTMIN+3

CMD ["/sbin/init"]
