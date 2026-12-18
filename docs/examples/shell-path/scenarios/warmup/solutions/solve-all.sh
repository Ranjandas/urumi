#!/bin/sh
# Solve every lab question, so that `urumi pack test` can check the pack.
set -eu
cd "$URUMI_OUTPUT_WORKDIR"
printf '#!/bin/sh\necho "Hello, Urumi"\n' > hello.sh
chmod +x hello.sh
