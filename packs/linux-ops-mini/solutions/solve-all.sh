#!/usr/bin/env sh
set -eu

PROJECT="${URUMI_OUTPUT_COMPOSE_PROJECT:?URUMI_OUTPUT_COMPOSE_PROJECT is required}"

docker compose -p "${PROJECT}" -f infra/docker-compose.yaml exec -T server bash -eu <<'EOF'
# 1. Share a folder with a team
groupadd -f editors
usermod -aG editors asha
usermod -aG editors ben
mkdir -p /srv/docs
chgrp editors /srv/docs
chmod 2770 /srv/docs

# 2. Bring the website back
sed -i 's|root /var/www/shop$|root /var/www/shop;|' /etc/nginx/sites-enabled/shop
chmod 644 /var/www/shop/index.html
nginx

# 3. Find the errors in the log
awk '$9 >= 500' /var/log/shop/access.log | wc -l > /root/answers/errors.txt
awk '$9 >= 500 {print $1}' /var/log/shop/access.log | sort | uniq -c | sort -rn | awk 'NR == 1 {print $2}' > /root/answers/address.txt

# 4. Back up the folder every night
cat > /usr/local/bin/backup-shop <<'SCRIPT'
#!/bin/sh
tar -czf /var/backups/shop.tar.gz -C /var/www shop
SCRIPT
chmod 755 /usr/local/bin/backup-shop
echo '30 2 * * * root /usr/local/bin/backup-shop' > /etc/cron.d/backup-shop
EOF
