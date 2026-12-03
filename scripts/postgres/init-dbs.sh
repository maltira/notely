#!/bin/sh
set -eu

# создаёт изолированную бд, отдельного пользователя-владельца и необходимые расширения
create_service_db() {
    db="$1"
    user="$2"
    pass="$3"
    enable_trgm="${4:-false}"

    if [ -z "$db" ] || [ -z "$user" ] || [ -z "$pass" ]; then
        echo "missing db/user/pass for $db" >&2
        exit 1
    fi

    echo "configuring database=$db owner=$user"

    psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
        DO \$\$
        BEGIN
            IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = '${user}') THEN
                EXECUTE format('CREATE ROLE %I WITH LOGIN PASSWORD %L', '${user}', '${pass}');
            END IF;
        END
        \$\$;

        SELECT format('CREATE DATABASE %I OWNER %I', '${db}', '${user}')
        WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '${db}')\gexec

        REVOKE ALL ON DATABASE "${db}" FROM PUBLIC;
        GRANT ALL PRIVILEGES ON DATABASE "${db}" TO "${user}";
EOSQL

    psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$db" <<-EOSQL
        REVOKE ALL ON SCHEMA public FROM PUBLIC;
        ALTER SCHEMA public OWNER TO "${user}";
        CREATE EXTENSION IF NOT EXISTS pgcrypto;
EOSQL

    if [ "$enable_trgm" = "true" ]; then
        psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$db" <<-EOSQL
            CREATE EXTENSION IF NOT EXISTS pg_trgm;
EOSQL
    fi
}

create_service_db "$IDENTITY_DB_NAME" "$IDENTITY_DB_USER" "$IDENTITY_DB_PASS" "true"
create_service_db "$PUBLICATION_DB_NAME" "$PUBLICATION_DB_USER" "$PUBLICATION_DB_PASS" "true"
create_service_db "$SUBSCRIPTION_DB_NAME" "$SUBSCRIPTION_DB_USER" "$SUBSCRIPTION_DB_PASS" "false"
create_service_db "$NOTIFICATION_DB_NAME" "$NOTIFICATION_DB_USER" "$NOTIFICATION_DB_PASS" "false"
create_service_db "$MEDIA_DB_NAME" "$MEDIA_DB_USER" "$MEDIA_DB_PASS" "false"

echo "all service databases initialized successfully"
