# base pinned by digest for reproducible builds (nginx:alpine as of 2026-12-21);
# bump deliberately to pick up nginx/alpine security fixes
FROM nginx:alpine@sha256:25a0ee122bb000ec1286aa01f6dd34c8e01fb1a2c730e723398c513093cdc2c8
COPY dist /opt/frontend/dist
COPY server.conf /etc/nginx/conf.d/server.conf
COPY nginx.conf /etc/nginx/nginx.conf
COPY ssl /etc/nginx/ssl
EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]