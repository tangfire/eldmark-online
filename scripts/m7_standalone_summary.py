#!/usr/bin/env python3
"""M7-02 §D: merge standalone bot report + Zone /metrics start/end samples."""
import argparse
import json
import os
import sys


def load_metrics(path):
    vals = {}
    if not os.path.exists(path):
        return vals
    with open(path, "r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            parts = line.split()
            if len(parts) < 2:
                continue
            try:
                v = float(parts[1])
            except ValueError:
                continue
            vals[parts[0]] = int(v) if v == int(v) else v
    return vals


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--scenario", required=True)
    ap.add_argument("--clients", type=int, required=True)
    ap.add_argument("--label", required=True)
    args = ap.parse_args()
    sc = args.scenario
    with open(os.path.join(sc, "bot.json"), "r", encoding="utf-8") as fh:
        bot = json.load(fh)
    ms = load_metrics(os.path.join(sc, "zone-metrics-start.txt"))
    me = load_metrics(os.path.join(sc, "zone-metrics-end.txt"))

    def d(k):
        return me.get(k, 0) - ms.get(k, 0)

    win = float(bot.get("window_s") or 0.0)
    def pct(k):
        return me.get(k, 0)

    cpu_s = d("process_cpu_seconds")
    out = {
        "label": args.label,
        "clients": args.clients,
        "window_s": win,
        "warmup_s": bot.get("warmup_s"),
        "bot": bot,
        "zone_window": {
            "ticks": d("tickfire_zone_ticks"),
            "tickfire_zero_samples": d("tickfire_zone_tick_zero_samples"),
            "over_budget": d("tickfire_zone_tick_over_budget"),
            "lag_resets": d("tickfire_zone_tick_lag_resets"),
            "tickfire_p50_us": pct("tickfire_zone_tick_p50_us"),
            "tickfire_p95_us": pct("tickfire_zone_tick_p95_us"),
            "tickfire_p99_us": pct("tickfire_zone_tick_p99_us"),
            "tickfire_max_us": pct("tickfire_zone_tick_max_us"),
            "game_tick_samples": pct("game_tick_samples"),
            "game_tick_zero_samples": pct("game_tick_zero_samples"),
            "game_tick_mean_us": pct("game_tick_mean_us"),
            "game_tick_p50_us": pct("game_tick_p50_us"),
            "game_tick_p95_us": pct("game_tick_p95_us"),
            "game_tick_p99_us": pct("game_tick_p99_us"),
            "game_tick_max_us": pct("game_tick_max_us"),
            "snapshots_sent": d("tickfire_zone_snapshots_sent"),
            "events_sent": d("tickfire_zone_events_sent"),
            "events_acked": d("tickfire_zone_events_acked"),
            "events_dropped": d("tickfire_zone_events_dropped"),
            "inputs_accepted": d("tickfire_zone_inputs_accepted"),
            "inputs_rejected": d("tickfire_zone_inputs_rejected"),
            "input_mailbox_overwrites": d("tickfire_zone_input_mailbox_overwrites"),
            "control_drops": d("tickfire_zone_control_drops"),
            "bad_datagrams": d("tickfire_zone_bad_datagrams"),
            "unknown_session": d("tickfire_zone_unknown_session"),
            "send_errors": d("tickfire_zone_send_errors"),
            "kick_timeout": d("tickfire_zone_kick_timeout"),
            "transport_bytes_in": d("tickfire_transport_bytes_in"),
            "transport_bytes_out": d("tickfire_transport_bytes_out"),
            "transport_packets_in": d("tickfire_transport_packets_in"),
            "transport_packets_out": d("tickfire_transport_packets_out"),
            "attacks_started": d("game_attacks_started"),
            "hits_resolved": d("game_hits_resolved"),
            "hits_rejected": d("game_hits_rejected"),
            "deaths": d("game_deaths"),
            "respawns": d("game_respawns"),
            "projectiles_fired": d("game_projectiles_fired"),
            "projectiles_impact": d("game_projectiles_impact"),
            "projectiles_expired": d("game_projectiles_expired"),
            "projectiles_peak": pct("game_projectiles_peak"),
            "status_applied": d("game_status_applied"),
            "nav_searches": d("game_nav_searches"),
            "nav_failures": d("game_nav_failures"),
            "nav_replans": d("game_nav_replans"),
            "nav_stalls": d("game_nav_stalls"),
            "nav_teleports": d("game_nav_teleports"),
            "fortress_puts": d("game_fortress_persist_puts"),
            "fortress_put_ok": d("game_fortress_persist_put_ok"),
            "fortress_put_failed": d("game_fortress_persist_put_failed"),
            "fortress_put_conflicts": d("game_fortress_persist_put_conflicts"),
            "fortress_backoffs": d("game_fortress_persist_backoffs"),
            "fortress_queue_full": d("game_fortress_persist_queue_full"),
            "fortress_pending": pct("game_fortress_persist_pending"),
            "fortress_in_flight": pct("game_fortress_persist_in_flight"),
            "fortress_peak_pending": pct("game_fortress_persist_peak_pending"),
        },
        "zone_end_gauges": {
            "sessions": pct("tickfire_zone_sessions"),
            "live_entities": pct("game_live_entities"),
            "live_npcs": pct("game_live_npcs"),
            "live_projectiles": pct("game_live_projectiles"),
            "live_status_effects": pct("game_live_status_effects"),
            "goroutines": pct("process_goroutines"),
            "heap_alloc_bytes": pct("process_heap_alloc_bytes"),
            "heap_inuse_bytes": pct("process_heap_inuse_bytes"),
            "heap_sys_bytes": pct("process_heap_sys_bytes"),
            "total_alloc_bytes": pct("process_total_alloc_bytes"),
            "num_gc": pct("process_num_gc"),
            "gc_pause_total_ns": pct("process_gc_pause_total_ns"),
        },
        "zone_start_gauges": {
            "goroutines": ms.get("process_goroutines", 0),
            "heap_alloc_bytes": ms.get("process_heap_alloc_bytes", 0),
        },
        "zone_process_window": {
            "cpu_seconds": cpu_s,
            "cpu_percent_of_one_core": (cpu_s / win * 100.0) if win > 0 else 0.0,
            "gc_count": d("process_num_gc"),
            "gc_pause_total_ns": d("process_gc_pause_total_ns"),
        },
    }

    checks = []

    def chk(name, ok, detail):
        checks.append({"check": name, "ok": bool(ok), "detail": detail})

    chk("clients_connected", bot.get("clients_connected") == args.clients and bot.get("clients_failed") == 0,
        f"{bot.get('clients_connected')}/{args.clients} failed={bot.get('clients_failed')}")
    bw = bot.get("window", {})
    chk("zero_snapshot_clients", bw.get("zero_snapshot_clients") == 0, str(bw.get("zero_snapshot_clients")))
    hz = bw.get("snapshot_hz_per_client", 0)
    chk("snapshot_hz_25_35", 25 <= hz <= 35, f"{hz:.2f} Hz/client")
    zt = out["zone_window"]["ticks"]
    chk("window_ticks_ge_90pct", zt >= win * 60 * 0.9, f"ticks={zt} expected~{win*60:.0f}")
    gs = out["zone_window"]["game_tick_samples"]
    chk("game_tick_window_samples", gs >= zt * 0.95, f"samples={gs} ticks={zt}")
    chk("game_tick_zero_samples", out["zone_window"]["game_tick_zero_samples"] == 0,
        str(out["zone_window"]["game_tick_zero_samples"]))
    chk("over_budget_zero", out["zone_window"]["over_budget"] == 0, str(out["zone_window"]["over_budget"]))
    chk("inputs_rejected_zero", out["zone_window"]["inputs_rejected"] == 0, str(out["zone_window"]["inputs_rejected"]))
    chk("events_dropped_zero", out["zone_window"]["events_dropped"] == 0, str(out["zone_window"]["events_dropped"]))
    chk("control_drops_zero", out["zone_window"]["control_drops"] == 0, str(out["zone_window"]["control_drops"]))
    chk("combat_participated", out["zone_window"]["attacks_started"] > 0 and out["zone_window"]["hits_resolved"] > 0,
        f"attacks={out['zone_window']['attacks_started']} hits={out['zone_window']['hits_resolved']}")
    chk("projectiles_participated", out["zone_window"]["projectiles_fired"] > 0 and out["zone_window"]["projectiles_impact"] > 0,
        f"fired={out['zone_window']['projectiles_fired']} impact={out['zone_window']['projectiles_impact']}")
    chk("fortress_store_ok", out["zone_window"]["fortress_put_failed"] == 0 and out["zone_window"]["fortress_queue_full"] == 0,
        f"puts={out['zone_window']['fortress_puts']} ok={out['zone_window']['fortress_put_ok']} failed={out['zone_window']['fortress_put_failed']}")
    chk("sessions_end", out["zone_end_gauges"]["sessions"] == args.clients,
        f"{out['zone_end_gauges']['sessions']}/{args.clients}")
    # bounded after the measurement window: goroutine count must not grow
    g0 = out["zone_start_gauges"]["goroutines"]
    g1 = out["zone_end_gauges"]["goroutines"]
    chk("goroutines_bounded", g1 <= g0 + 20, f"{g0}->{g1}")

    failed = [c for c in checks if not c["ok"]]
    out["checks"] = checks
    out["verdict"] = "PASS" if not failed else "FAIL"
    with open(os.path.join(sc, "summary.json"), "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=2, sort_keys=True)
    zw = out["zone_window"]
    print(f"[{args.label}] verdict={out['verdict']} clients={args.clients} window={win:.1f}s")
    print(f"  snapshots: bot {bw.get('snapshot_hz_per_client', 0):.2f} Hz/client, zone sent={zw['snapshots_sent']}, "
          f"events sent={zw['events_sent']} acked={zw['events_acked']} dropped={zw['events_dropped']}")
    print(f"  tick window: ticks={zw['ticks']} game_tick(samples={zw['game_tick_samples']} zero={zw['game_tick_zero_samples']}) "
          f"p50={zw['game_tick_p50_us']:.1f} p95={zw['game_tick_p95_us']:.1f} p99={zw['game_tick_p99_us']:.1f} max={zw['game_tick_max_us']:.1f} us; "
          f"tickfire p50={zw['tickfire_p50_us']} p95={zw['tickfire_p95_us']} p99={zw['tickfire_p99_us']} max={zw['tickfire_max_us']} us zero={zw['tickfire_zero_samples']} over_budget={zw['over_budget']}")
    print(f"  actions: attacks={zw['attacks_started']} hits={zw['hits_resolved']} deaths={zw['deaths']} respawns={zw['respawns']} "
          f"projectiles fired={zw['projectiles_fired']} impact={zw['projectiles_impact']} expired={zw['projectiles_expired']} peak={zw['projectiles_peak']} "
          f"status_applied={zw['status_applied']}")
    print(f"  process: cpu={out['zone_process_window']['cpu_percent_of_one_core']:.2f}% of 1 core, goroutines={g0}->{g1}, "
          f"heap_alloc={out['zone_end_gauges']['heap_alloc_bytes']} heap_sys={out['zone_end_gauges']['heap_sys_bytes']} "
          f"gc={out['zone_process_window']['gc_count']} pause_ms={out['zone_process_window']['gc_pause_total_ns']/1e6:.2f}")
    print(f"  gauges: entities={out['zone_end_gauges']['live_entities']} npcs={out['zone_end_gauges']['live_npcs']} "
          f"projectiles={out['zone_end_gauges']['live_projectiles']} statuses={out['zone_end_gauges']['live_status_effects']} "
          f"fortress pending={zw['fortress_pending']} peak={zw['fortress_peak_pending']}")
    print(f"  network: bytes_in={zw['transport_bytes_in']} bytes_out={zw['transport_bytes_out']} "
          f"packets_in={zw['transport_packets_in']} packets_out={zw['transport_packets_out']} "
          f"bot_bytes_in={bw.get('bytes_in')} bot_packets_in={bw.get('packets_in')}")
    print(f"  navigation: searches={zw['nav_searches']} replans={zw['nav_replans']} failures={zw['nav_failures']} stalls={zw['nav_stalls']}")
    if failed:
        for c in failed:
            print(f"  FAIL {c['check']}: {c['detail']}")
        sys.exit(1)


if __name__ == "__main__":
    main()
