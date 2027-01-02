FROM node:24-bookworm-slim
WORKDIR /e2e
COPY package.json package-lock.json ./
ENV PLAYWRIGHT_BROWSERS_PATH=/browsers
RUN npm ci --no-fund --no-audit \
    && npx playwright install --with-deps --only-shell chromium
COPY playwright.config.ts restart.mjs ./
COPY tests/ tests/
USER node
CMD ["node_modules/.bin/playwright", "test"]
