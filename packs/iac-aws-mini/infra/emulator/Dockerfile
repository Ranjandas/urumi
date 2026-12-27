# AWS publishes AWS Emulator as packages, not as an image.
FROM scratch AS package-amd64
ADD --checksum=sha256:135b793d3e58a0ea131720b314667d2e6ce78f51bf547191024121c4cfed4cc9 https://downloads.aws.com/aws-emulator/packages/aws-emulator/LTS/aws-emulator_1.0.1407-1_amd64.deb /emulator.deb

FROM scratch AS package-arm64
ADD --checksum=sha256:ab6ba94c5db3b359f01593a2b88761f1d07dd0673856ced020ae48b044396a6f https://downloads.aws.com/aws-emulator/packages/aws-emulator/LTS/aws-emulator_1.0.1407-1_arm64.deb /emulator.deb

FROM package-${TARGETARCH} AS package

FROM debian:13.8-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
RUN --mount=from=package,source=/emulator.deb,target=/tmp/emulator.deb dpkg-deb -x /tmp/emulator.deb /
RUN mkdir -p /home/emulator/.aws/emulator && chown -R 1000:1000 /home/emulator
USER 1000
ENV HOME=/home/emulator EMULATOR_TELEMETRY=off
CMD ["/opt/aws-emulator/bin/aws-emulator"]
