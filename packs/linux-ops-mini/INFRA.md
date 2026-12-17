# Lab environment

You have one Debian server, and you are signed in as `root`.

| What | Where |
| --- | --- |
| Shop website | `/var/www/shop` |
| Web server settings | `/etc/nginx/sites-enabled/shop` |
| Web server log | `/var/log/shop/access.log` |
| Your answer files | `/root/answers` |

The server is a container, so there is no `systemctl`. Start the web server with `nginx`, and reload it with `nginx -s reload`.

To edit files, use `nano` or `vi`.
