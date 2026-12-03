#!/bin/sh
set -eu

# настройка бакетов minio для аватаров и картинок постов
mc alias set local http://minio:9000 "${MINIO_ROOT_USER}" "${MINIO_ROOT_PASSWORD}"

for bucket in "${MINIO_AVATARS_BUCKET:-avatars}" "${MINIO_PUBLICATIONS_BUCKET:-publications}"; do
    echo "ensuring bucket: ${bucket}"
    mc mb --ignore-existing "local/${bucket}"
    mc anonymous set download "local/${bucket}"
done

echo "minio buckets initialized successfully"
