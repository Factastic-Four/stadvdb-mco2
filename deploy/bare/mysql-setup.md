# MySQL 8 on a plain Linux machine (bare binary mode)

Do this on each of the three machines. MySQL stays local: the node connects to
`127.0.0.1`, and no other machine ever needs to reach MySQL.

## 1. Install

Ubuntu or Debian:

```bash
sudo apt update
sudo apt install -y mysql-server
sudo systemctl enable --now mysql
mysql --version        # must say 8.x
```

Other distributions: install the MySQL 8 server package of your distribution, then start it.

## 2. Create the database and a user

```bash
sudo mysql
```

```sql
CREATE DATABASE mco2 CHARACTER SET utf8mb4;
CREATE USER 'mco2'@'localhost' IDENTIFIED BY 'CHANGE_ME_db_password';
GRANT ALL PRIVILEGES ON mco2.* TO 'mco2'@'localhost';
FLUSH PRIVILEGES;
```

Use a password of letters and digits only, and the same one in the env file. The node creates
its tables itself when it starts, so there is no schema to load.

## 3. Check that it works and stays local

```bash
mysql -umco2 -p -h127.0.0.1 mco2 -e 'SELECT 1'
sudo ss -ltn | grep 3306          # must show 127.0.0.1:3306, not 0.0.0.0:3306
```

## 4. Put the connection in the env file

In the node's env file (`/etc/mco2/node.env` or `deploy/env/<role>.cloud.env`):

```
DATABASE_DSN="mco2:CHANGE_ME_db_password@tcp(127.0.0.1:3306)/mco2?parseTime=true"
```

Keep `?parseTime=true`: the web page and the loader need it. Then run
`./bin/dev-linux-amd64 cloudcheck /etc/mco2/node.env` to test the connection.
