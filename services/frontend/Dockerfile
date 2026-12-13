FROM node:24-alpine AS frontend
WORKDIR /app
COPY services/frontend/package.json services/frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY services/frontend/index.html services/frontend/tsconfig.json services/frontend/vite.config.ts ./
COPY services/frontend/src ./src
COPY services/frontend/public ./public
RUN npm run build

FROM nginx:1.27-alpine
COPY --from=frontend /app/dist/ /usr/share/nginx/html/
