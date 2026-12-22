FROM nginx:alpine

# 站点配置：动态解析 backend 服务名（Docker 内置 DNS 127.0.0.11）
COPY nginx.conf /etc/nginx/conf.d/default.conf

# 静态页面，无 Node 构建步骤
COPY index.html subscribe.html app.js style.css /usr/share/nginx/html/

# 构建期校验 nginx 配置语法
RUN nginx -t

EXPOSE 80
