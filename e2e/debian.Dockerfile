FROM docker.io/library/debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends systemd systemd-sysv podman catatonit passt fuse-overlayfs uidmap dbus-user-session libpam-systemd procps skopeo git curl ca-certificates netavark aardvark-dns crun nftables iptables >/dev/null
RUN mkdir -p /etc/containers && echo '{"default":[{"type":"insecureAcceptAnything"}]}' > /etc/containers/policy.json && skopeo copy -q docker://quay.io/prometheus/busybox:latest oci:/image:1
RUN useradd -m -u 1001 -s /bin/bash home \
 && echo 'home:100000:65536' | tee /etc/subuid >/etc/subgid \
 && mkdir -p /var/lib/systemd/linger && touch /var/lib/systemd/linger/home \
 && install -d -o home -g home /home/home/.local /home/home/.local/share /home/home/.local/share/containers
# A normal installation has udev and a network manager for this.
RUN echo 'z /dev/net/tun 0666 - - -' >/etc/tmpfiles.d/tun.conf \
 && systemctl add-wants multi-user.target network-online.target
RUN systemctl mask systemd-logind-varlink.socket getty.target console-getty.service
COPY booted.service /etc/systemd/system/
RUN systemctl enable booted.service
VOLUME ["/var/lib/containers", "/home/home/.local/share/containers"]
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
