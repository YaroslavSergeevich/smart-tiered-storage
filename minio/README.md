# MinIO SSD и HDD

Оба экземпляра используют один образ `smart-tiered-storage-minio:RELEASE.2025-10-15T17-29-55Z`. Многоэтапный `Dockerfile` устанавливает бинарник из [официального релиза MinIO](https://github.com/minio/minio/releases/tag/RELEASE.2025-10-15T17-29-55Z) через `go install` в Go 1.25, затем копирует его в Debian Bookworm Slim. [Репозиторий MinIO](https://github.com/minio/minio) архивирован. Зафиксированный релиз предназначен для изолированного учебного стенда.

Заполните переменные `SSD_*` и `HDD_*` в `.env` из [шаблона](../.env.example). У каждого сервера собственные учётные данные, приватный бакет и том `/data`. Backend создаёт отсутствующие бакеты во время запуска. В сети Compose S3 доступен по `minio-ssd:9000` и `minio-hdd:9010`, консоли — на 9001 и 9011 соответственно. Порты остаются внутри Compose.

Из корня запустите `docker compose up --build`. Для отдельной сборки образа используйте `docker compose build minio-ssd`. Первая сборка требует сети для базовых образов, пакетов Debian и исходников и зависимостей Go.

```sh
docker compose exec minio-ssd curl --fail --silent http://127.0.0.1:9000/minio/health/ready
docker compose exec minio-hdd curl --fail --silent http://127.0.0.1:9010/minio/health/ready
docker compose images
```

Ожидаются два успешных healthcheck и общий ID образа. Независимую запись и чтение на обоих дисках проверьте через приложение по [T4](../docs/TESTING.md#t4-передача-и-дедупликация). Тома и порт сверяются в [T1](../docs/TESTING.md#t1-стенд-и-запуск).
