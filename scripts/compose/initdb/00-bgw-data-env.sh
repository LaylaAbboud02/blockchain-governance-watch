#!/bin/sh
# Run by the PostgreSQL image's entrypoint at the first initialization of a
# new data directory only (after initdb, before the server accepts
# connections). Writes the data-environment marker that
# scripts/compose/data-guard.sh checks at every later start (D-104).
# Executable with a shebang, and safe to source: the entrypoint runs it when
# the mount looks executable (Docker Desktop's file sharing reports it so
# even for mode 644) and sources it otherwise. A failure aborts the
# initialization, so a new directory never stays unmarked by accident.
printf '%s\n' "${BGW_DATA_ENV:?BGW_DATA_ENV is not set}" >"$PGDATA/bgw-data-env"
echo "bgw data guard: marked $PGDATA as '$BGW_DATA_ENV'"
