# Task ci-databases's shell, kept out of Taskfile.yml, whose lint refuses it.
set -eo pipefail
# The runner's account reads each file and hands it to psql on stdin, so the postgres account
# needs no read of the checkout.
as_postgres() { sudo -u postgres psql -v ON_ERROR_STOP=1; }
sudo systemctl start postgresql.service
for _ in 1 2; do
  as_postgres < ddl/testdata/postgres.sql
done
as_postgres < ddl/testdata/postgres_views.sql
