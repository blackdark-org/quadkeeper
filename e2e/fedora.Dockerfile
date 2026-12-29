FROM docker.io/library/fedora:46@sha256:78bb31de333664aa76c4bf54306791cd294c0bd4fbcfc4346e2286261de544c4
RUN dnf -y -q install systemd podman passt fuse-overlayfs shadow-utils dbus-broker procps-ng skopeo git-core && dnf clean all
RUN skopeo copy -q docker://quay.io/prometheus/busybox:latest oci:/image:1
RUN useradd -u 1001 home \
 && echo 'home:100000:65536' | tee /etc/subuid >/etc/subgid \
 && mkdir -p /var/lib/systemd/linger && touch /var/lib/systemd/linger/home \
 && install -d -o home -g home /home/home/.local /home/home/.local/share /home/home/.local/share/containers \
 && chmod u+s /usr/bin/newuidmap /usr/bin/newgidmap
RUN systemctl mask systemd-resolved systemd-networkd systemd-logind-varlink.socket getty.target console-getty.service
COPY booted.service /etc/systemd/system/
RUN systemctl enable booted.service
VOLUME ["/var/lib/containers", "/home/home/.local/share/containers"]
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
