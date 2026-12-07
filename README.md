# Highload: анализ потока метрик на Go

Учебное HTTP-приложение. Принимает события с CPU и RPS, строит прогноз RPS для каждого независимого потока и помечает аномалии. Внешних AI API нет.

## API

- `POST /analyze` и `POST /metrics` принимают JSON с полями `stream` (идентификатор устройства/канала), `timestamp` (RFC 3339), `cpu` (0..100), `rps` (неотрицательное число). Ответ содержит результат анализа.
- `GET /analyze?stream=demo` выдаёт последний расчёт из Redis; `&mode=recompute` читает окно из Redis и вычисляет тот же ответ заново для контрольного сравнения.
- `GET /metrics` отдаёт метрики Prometheus. Доступность приложения и Redis проверяются отдельно в `/healthz` и `/readyz`.

```bash
docker compose up --build -d
curl -fsS http://127.0.0.1:8080/readyz
curl -sS -H 'Content-Type: application/json' \
   --data '{"stream":"demo","timestamp":"2026-12-07T10:00:00Z","cpu":30,"rps":503}' \
   http://127.0.0.1:8080/analyze
curl -sS 'http://127.0.0.1:8080/analyze?stream=demo'
go test -race -v ./...
```

## Статистика и конкурентность

Для z-score берутся среднее и стандартное отклонение предыдущих 50 событий по RPS. Аномалия — `abs(z) > 2`. До накопления 50 предыдущих наблюдений `ready=false`; эти события не входят в метрики аномалий. Порог минимального стандартного отклонения 1 RPS предотвращает деление на ноль. Прогноз следующего значения — среднее последних 50 событий, уже с текущим. Метрика CPU сохраняется как часть входного события; CPU процесса для HPA и RPS сигнала для обнаружения аномалий не смешиваются. Время является меткой события, порядок окна — порядок записи в Redis, не порядок event time.

HTTP передаёт событие в буферизированный канал; goroutines обсчитывают окно. Redis хранит окно и готовое представление. Транзакционное сравнение старого состояния и запись двух ключей защищают от потери обновлений между репликами; статистика полностью считается на Go. TTL — 1 час, `volatile-lru`, Redis без персистентности: удаление ключа может привести к повторному прогреву, поэтому это не надёжное хранилище телеметрии. При недоступности Redis приём и готовность возвращают 503. В учебной реализации нет идемпотентности и перераспределения горячих потоков.

## Kubernetes

Для KillerCoda используется готовый кластер, отдельный namespace `highload`, Ingress NGINX и Metrics Server. Для локального повторения можно взять Minikube Docker с 2 CPU / 4 ГБ, включить `ingress` и `metrics-server`, собрать образ и выполнить `minikube image load highload-analyzer:1.0.0`. Для учебной облачной сборки есть также `Dockerfile.prebuilt`, который упаковывал проверенные статические двоичные файлы.

```bash
docker build -t highload-analyzer:1.0.0 .
minikube image load highload-analyzer:1.0.0
kubectl apply -f k8s/app.yaml
kubectl -n highload create secret generic grafana-admin \
   --from-literal=password="$(openssl rand -hex 18)"
kubectl apply -f k8s/dashboards.yaml -f k8s/monitoring.yaml
kubectl -n highload get deploy,pods,svc,ingress,hpa
kubectl -n highload top pods
```

Код выставляет 2 исходные реплики, HPA от 2 до 5 с целью 70% CPU. Redis, Prometheus, Grafana и Alertmanager имеют внутренние сервисы. Ingress маршрутизирует только `/analyze` и `/metrics` при `Host: highload.local`. Для промышленных сред нужны TLS, аутентификация, отдельная закрытая ручка метрик и современный поддерживаемый контроллер вместо учебного NGINX.

Дашборды: **Traffic and latency** (RPS, p95, неуспешные ответы, число целей) и **Anomalies and cache** (темп и доля аномалий, попадания в кэш, CPU). Правило `AnalyzerAnomalies` срабатывает после превышения 5 аномалий в минуту. Получатель Alertmanager только учебный, без внешней рассылки.

## Проверки

`cmd/load` работает только с локальным контейнером или DNS сервиса в выделенном кластере. Генератор измеряет HTTP 2xx, статусы ошибок, пропущенные интервалы, p50/p95/p99 и реальный RPS. Для Kubernetes генератор обращается к Service, а не к отдельному pod через port-forward.

```bash
go run ./cmd/load -target http://127.0.0.1:8080 -mode ingest -rps 1100 -seconds 35
go test -bench BenchmarkWindow50 -benchmem -cpuprofile /tmp/hl-cpu.pprof .
go tool pprof -top /tmp/hl-cpu.pprof
```

В учебном окружении сравнение кэша проводится на одинаково прогретом наборе GET-запросов: режим готового значения и пересчёт из Redis. Рост скорости стенда нельзя переносить на production без отдельного теста. Результаты реальных прогонов и исходные логи представлены в приложении.

## Состав проекта

- `main.go`, `stats.go`: HTTP, очередь обработки и статистика.
- `redis.go`: небольшой RESP-адаптер с пулом подключений и атомарной записью.
- `stats_test.go`, `cmd/load`: тест детектора, профиль и ограниченный генератор нагрузки.
- `k8s/`: приложение, HPA, Ingress, сбор метрик, оповещение и два дашборда.
- [Результаты измерений](docs/results.md); исходные логи и отчёт переданы отдельно и в публичный Git не включены.

Для контрольной нагрузки после развёртывания используйте `k8s/load-job.yaml`. Проверьте контекст kubectl и запускайте Job только в выделенной учебной среде.

Если нужно повторить именно упаковку бинарников, использованную на облачном стенде:

```bash
mkdir -p build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o build/analyzer .
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o build/load ./cmd/load
docker build -f Dockerfile.prebuilt -t highload-analyzer:1.0.0 .
```
