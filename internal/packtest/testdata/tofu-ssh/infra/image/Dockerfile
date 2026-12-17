FROM alpine:3.21
RUN apk add --no-cache openssh-server openssh-sftp-server \
 && adduser -D -s /bin/sh learner && passwd -u learner \
 && mkdir -p /home/learner/.ssh && chown learner /home/learner/.ssh && chmod 700 /home/learner/.ssh
CMD ["/usr/sbin/sshd", "-D", "-e", "-h", "/etc/ssh/lab_host_key", "-o", "PasswordAuthentication=no", "-o", "StrictModes=no"]
