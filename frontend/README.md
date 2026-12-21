# Браузерный интерфейс

- Из корня проекта с заполненным окружением запустите `docker compose up --build`. Приложение доступно на [localhost](http://localhost/), Swagger UI — на [localhost/docs/](http://localhost/docs/).
- Для проверки исходников из `frontend/` в Node.js 24 выполните `npm ci`, `node --test`, `npm run typecheck` и `npm run build`.

Контейнер frontend собирает интерфейс и при запуске копирует статику в общий том. Nginx раздаёт её после завершения копирования и проверки готовности API.
