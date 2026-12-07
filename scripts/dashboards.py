#!/usr/bin/env python3
"""Regenerate the two versioned Grafana dashboards without third-party modules."""
import json
from pathlib import Path
DS = {"type":"prometheus","uid":"prom"}
DEFS = [
 ("traffic","01 Traffic and latency", [
  ("RPS", 'sum(rate(analyzer_http_requests_total[1m]))'),
  ("p95 latency (seconds)", 'histogram_quantile(0.95,sum by (le)(rate(analyzer_http_seconds_bucket[1m])))'),
  ("Non-2xx RPS", 'sum(rate(analyzer_http_requests_total{code!~"2.."}[1m]))'),
  ("Ready replicas (Prometheus targets)", 'sum(up{job="analyzer"})'),
 ]),
 ("analytics","02 Anomalies and cache", [
  ("Anomalies per minute", 'sum(increase(analyzer_anomalies_total[1m]))'),
  ("Anomaly share", 'sum(rate(analyzer_anomalies_total[2m])) / clamp_min(sum(rate(analyzer_evaluated_total[2m])),0.001)'),
  ("Redis cache hits / sec", 'sum(rate(analyzer_cache_hits_total[1m]))'),
  ("Go CPU time / second", 'sum(rate(process_cpu_seconds_total{job="analyzer"}[1m]))'),
 ]),
]
data={}
for uid,title,definitions in DEFS:
    panels=[]
    for i,(label,expr) in enumerate(definitions):
        panels.append({"id":i+1, "type":"timeseries", "title":label,
          "gridPos":{"h":8,"w":12,"x":12*(i%2),"y":8*(i//2)}, "datasource":DS,
          "targets":[{"refId":"A","datasource":DS,"expr":expr}]})
    doc={"uid":f"highload-{uid}","title":title,"schemaVersion":39,"version":1,"refresh":"10s",
         "time":{"from":"now-20m","to":"now"},"panels":panels}
    data[uid+".json"]=json.dumps(doc,ensure_ascii=False)
out=Path(__file__).resolve().parents[1]/"k8s"/"dashboards.yaml"
out.write_text(json.dumps({"apiVersion":"v1","kind":"ConfigMap",
 "metadata":{"name":"grafana-dashboards","namespace":"highload"},"data":data},
 indent=2,ensure_ascii=False)+"\n")
