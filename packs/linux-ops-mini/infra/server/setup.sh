#!/bin/sh
# Puts the server in its starting state when the image is built.
set -eu

# Question 1: the two people who share a folder.
useradd --create-home --shell /bin/bash asha
useradd --create-home --shell /bin/bash ben
useradd --create-home --shell /bin/bash guest

# Question 2: a web server with a broken configuration and a page it can't read.
mkdir -p /var/www/shop
echo '<h1>Welcome to the shop</h1>' > /var/www/shop/index.html
chmod 600 /var/www/shop/index.html
rm -f /etc/nginx/sites-enabled/default
cat > /etc/nginx/sites-enabled/shop <<'CONF'
server {
    listen 8080;
    server_name _;
    root /var/www/shop
    index index.html;
}
CONF

# Question 3: 600 requests. 10.0.0.23 gets the most errors, but 10.0.0.7 sends the most requests.
mkdir -p /var/log/shop
awk 'BEGIN {
  for (i = 0; i < 600; i++) {
    ip = "10.0.0." (i % 3 == 0 ? 7 : 10 + i % 17)
    status = 200
    if (i % 25 == 0) status = 404
    if (i % 40 == 1) { status = 500; ip = "10.0.0.23" }
    if (i % 60 == 2) { status = 503; ip = "10.0.0.14" }
    if (i % 100 == 3) { status = 500; ip = "10.0.0.7" }
    path = (i % 4 == 0 ? "/cart" : i % 4 == 1 ? "/orders/500" : "/products/" i)
    printf "%s - - [12/Mar/2026:%02d:%02d:%02d +0000] \"GET %s HTTP/1.1\" %d %d\n", ip, 9 + int(i / 360), int(i / 6) % 60, (i % 6) * 10, path, status, 500 + i
  }
}' > /var/log/shop/access.log

mkdir -p /root/answers
