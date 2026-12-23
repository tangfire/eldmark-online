#!/usr/bin/env python3
"""M7-02/M7-03 §C: merge standalone bot report + Zone /metrics samples,
per-second world time series, nav-failure classification and tick-diag ring."""
import argparse
import json
import os
import sys
from collections import Counter


def load_metrics(path):
    vals = {}
    if not path or not os.path.exists(path):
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


def load_json(path):
    if not path or not os.path.exists(path):
        return None
    try:
        with open(path, "r", encoding="utf-8") as fh:
            return json.load(fh)
    except Exception:  # noqa: BLE001
        return None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--scenario", required=True)
    ap.add_argument("--clients", type=int, required=True)
    ap.add_argument("--label", required=True)
    ap.add_argument("--require-npc-load", action="store_true")
    ap.add_argument("--npc-config", default="")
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

    # World time series (1 s sampling during the window).
    series = bot.get("world_series") or []
    npc_series = {}
    if series:
        live = [int(s.get("live_npcs", 0)) for s in series]
        engaged = [int(s.get("npcs_engaged", 0)) for s in series]
        alive_samples = sum(1 for v in live if v > 0)
        eng_samples = sum(1 for v in engaged if v > 0)
        first, last = series[0], series[-1]
        def delta(k):
            return int(last.get(k, 0)) - int(first.get(k, 0))
        npc_series = {
            "samples": len(series),
            "covered_s": round(float(series[-1].get("sec", 0)) - float(series[0].get("sec", 0)), 2),
            "live_npcs_min": min(live),
            "live_npcs_max": max(live),
            "live_npcs_avg": round(sum(live) / len(live), 2),
            "alive_samples": alive_samples,
            "alive_fraction": round(alive_samples / len(live), 3),
            "engaged_min": min(engaged),
            "engaged_max": max(engaged),
            "engaged_avg": round(sum(engaged) / len(engaged), 2),
            "engaged_samples": eng_samples,
            "engaged_fraction": round(eng_samples / len(engaged), 3),
            "sessions_end": int(last.get("sessions", 0)),
            "npc_deaths": delta("npc_deaths"),
            "player_deaths": delta("player_deaths"),
            "npc_respawns": delta("npc_respawns"),
            "player_respawns": delta("player_respawns"),
            "npc_reinforcements": delta("npc_reinforcements"),
            "npc_target_lost": delta("npc_target_lost"),
            "nav_searches": delta("nav_searches"),
            "nav_failures": delta("nav_failures"),
            "nav_stalls": delta("nav_stalls"),
            "first_tick": int(first.get("tick", 0)),
            "last_tick": int(last.get("tick", 0)),
        }

    # Navigation failure classification ring.
    nav = load_json(os.path.join(sc, "nav-failures.json")) or {}
    nav_records_all = nav.get("records") or []
    bw0 = bot.get("window", {})
    w_first = int(bw0.get("first_server_tick", 0))
    w_last = int(bw0.get("last_server_tick", 0))
    if w_first and w_last:
        nav_records = [r for r in nav_records_all if w_first - 2 <= int(r.get("tick", 0)) <= w_last + 2]
    else:
        nav_records = nav_records_all
    nav_reason_counts = Counter(str(r.get("reason", "unknown")) for r in nav_records)
    nav_reason_counts_all = Counter(str(r.get("reason", "unknown")) for r in nav_records_all)
    nav_analysis = {
        "searches_process_total": nav.get("searches", 0),
        "failures_process_total": nav.get("failures", 0),
        "stalls_process_total": nav.get("stalls", 0),
        "replans_process_total": nav.get("replans", 0),
        "teleports_process_total": nav.get("teleports", 0),
        "recorded_in_window": len(nav_records),
        "recorded_reasons_in_window": dict(nav_reason_counts),
        "recorded_all": len(nav_records_all),
        "recorded_reasons_all": dict(nav_reason_counts_all),
        "sample_failures_in_window": nav_records[:8],
        "sample_failures_all": nav_records_all[:5],
    }

    # Bounded slow-tick diagnostics (only present in -tick-diag runs).
    diag = load_json(os.path.join(sc, "zone-tick-diag.json"))
    diag_analysis = None
    if diag:
        fw = bot.get("window", {})
        first_tick = int(fw.get("first_server_tick", 0))
        last_tick = int(fw.get("last_server_tick", 0))
        slow = diag.get("slow") or []
        in_window = [r for r in slow if first_tick <= int(r.get("tick", 0)) <= last_tick] if first_tick and last_tick else slow
        in_window.sort(key=lambda r: int(r.get("activity_span_ns", 0)), reverse=True)
        diag_analysis = {
            "summary": diag.get("summary") or {},
            "slow_records_total": len(slow),
            "slow_records_in_window": len(in_window),
            "window_first_tick": first_tick,
            "window_last_tick": last_tick,
            "slow_records_top": in_window[:8],
            "phase_order": diag.get("phase_order") or [],
        }

    out = {
        "label": args.label,
        "clients": args.clients,
        "window_s": win,
        "warmup_s": bot.get("warmup_s"),
        "npc_config": args.npc_config or None,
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
            "npc_deaths": d("game_npc_deaths"),
            "player_deaths": d("game_player_deaths"),
            "npc_respawns": d("game_npc_respawns"),
            "player_respawns": d("game_player_respawns"),
            "npc_reinforcements": d("game_npc_reinforcements"),
            "npc_target_lost": d("game_npc_target_lost"),
            "npc_combat_ticks": d("game_npc_combat_ticks"),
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
            "nav_fail_start_snap": d("game_nav_fail_start_snap"),
            "nav_fail_goal_snap": d("game_nav_fail_goal_snap"),
            "nav_fail_budget": d("game_nav_fail_budget"),
            "nav_fail_unreachable": d("game_nav_fail_unreachable"),
            "nav_fail_path_too_long": d("game_nav_fail_path_too_long"),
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
            "live_npcs_engaged": pct("game_live_npcs_engaged"),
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
        "world_series": npc_series,
        "nav_analysis": nav_analysis,
        "tick_diag": diag_analysis,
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
    g0 = out["zone_start_gauges"]["goroutines"]
    g1 = out["zone_end_gauges"]["goroutines"]
    chk("goroutines_bounded", g1 <= g0 + 20, f"{g0}->{g1}")
    if args.require_npc_load:
        chk("npc_series_present", bool(npc_series), f"samples={len(series)}")
        if npc_series:
            chk("npc_alive_all_samples", npc_series["live_npcs_min"] > 0,
                f"min={npc_series['live_npcs_min']} avg={npc_series['live_npcs_avg']} max={npc_series['live_npcs_max']} alive_frac={npc_series['alive_fraction']}")
            chk("npc_engaged_fraction_ge_50pct", npc_series["engaged_fraction"] >= 0.5,
                f"engaged_frac={npc_series['engaged_fraction']} avg={npc_series['engaged_avg']}")

    failed = [c for c in checks if not c["ok"]]
    out["checks"] = checks
    out["verdict"] = "PASS" if not failed else "FAIL"
    with open(os.path.join(sc, "summary.json"), "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=2, sort_keys=True)
    zw = out["zone_window"]
    print(f"[{args.label}] verdict={out['verdict']} clients={args.clients} window={win:.1f}s"
          + (f" config=({args.npc_config})" if args.npc_config else ""))
    print(f"  snapshots: bot {bw.get('snapshot_hz_per_client', 0):.2f} Hz/client, zone sent={zw['snapshots_sent']}, "
          f"events sent={zw['events_sent']} acked={zw['events_acked']} dropped={zw['events_dropped']}")
    print(f"  tick window: ticks={zw['ticks']} game_tick(samples={zw['game_tick_samples']} zero={zw['game_tick_zero_samples']}) "
          f"p50={zw['game_tick_p50_us']:.1f} p95={zw['game_tick_p95_us']:.1f} p99={zw['game_tick_p99_us']:.1f} max={zw['game_tick_max_us']:.1f} us; "
          f"tickfire p50={zw['tickfire_p50_us']} p95={zw['tickfire_p95_us']} p99={zw['tickfire_p99_us']} max={zw['tickfire_max_us']} us zero={zw['tickfire_zero_samples']} over_budget={zw['over_budget']}")
    print(f"  actions: attacks={zw['attacks_started']} hits={zw['hits_resolved']} deaths={zw['deaths']} respawns={zw['respawns']} "
          f"(npc d/r={zw['npc_deaths']}/{zw['npc_respawns']} player d/r={zw['player_deaths']}/{zw['player_respawns']} "
          f"reinforcements={zw['npc_reinforcements']} target_lost={zw['npc_target_lost']} npc_combat_ticks={zw['npc_combat_ticks']}) "
          f"projectiles fired={zw['projectiles_fired']} impact={zw['projectiles_impact']} expired={zw['projectiles_expired']} peak={zw['projectiles_peak']} "
          f"status_applied={zw['status_applied']}")
    if npc_series:
        print(f"  npc series: samples={npc_series['samples']} covered={npc_series['covered_s']}s live_npcs min/avg/max="
              f"{npc_series['live_npcs_min']}/{npc_series['live_npcs_avg']}/{npc_series['live_npcs_max']} alive_frac={npc_series['alive_fraction']} "
              f"engaged min/avg/max={npc_series['engaged_min']}/{npc_series['engaged_avg']}/{npc_series['engaged_max']} engaged_frac={npc_series['engaged_fraction']} "
              f"npc_deaths={npc_series['npc_deaths']} npc_respawns={npc_series['npc_respawns']} player_deaths={npc_series['player_deaths']} "
              f"nav_failures={npc_series['nav_failures']}")
    print(f"  process: cpu={out['zone_process_window']['cpu_percent_of_one_core']:.2f}% of 1 core, goroutines={g0}->{g1}, "
          f"heap_alloc={out['zone_end_gauges']['heap_alloc_bytes']} heap_sys={out['zone_end_gauges']['heap_sys_bytes']} "
          f"gc={out['zone_process_window']['gc_count']} pause_ms={out['zone_process_window']['gc_pause_total_ns']/1e6:.2f}")
    print(f"  gauges: entities={out['zone_end_gauges']['live_entities']} npcs={out['zone_end_gauges']['live_npcs']} "
          f"engaged={out['zone_end_gauges']['live_npcs_engaged']} projectiles={out['zone_end_gauges']['live_projectiles']} "
          f"statuses={out['zone_end_gauges']['live_status_effects']} fortress pending={zw['fortress_pending']} peak={zw['fortress_peak_pending']}")
    print(f"  network: bytes_in={zw['transport_bytes_in']} bytes_out={zw['transport_bytes_out']} "
          f"packets_in={zw['transport_packets_in']} packets_out={zw['transport_packets_out']} "
          f"bot_bytes_in={bw.get('bytes_in')} bot_packets_in={bw.get('packets_in')}")
    print(f"  navigation: searches={zw['nav_searches']} replans={zw['nav_replans']} failures={zw['nav_failures']} stalls={zw['nav_stalls']} "
          f"fail[start={zw['nav_fail_start_snap']} goal={zw['nav_fail_goal_snap']} budget={zw['nav_fail_budget']} "
          f"unreachable={zw['nav_fail_unreachable']} path_too_long={zw['nav_fail_path_too_long']}] "
          f"target_lost={zw['npc_target_lost']} recorded_in_window={len(nav_records)} reasons={dict(nav_reason_counts)}")
    if diag_analysis:
        ds = diag_analysis["summary"]
        print(f"  tick diag: threshold={ds.get('slow_threshold_ms')}ms total_ticks={ds.get('total_ticks')} slow={ds.get('slow_count')} "
              f"(in window {diag_analysis['slow_records_in_window']}, ticks {diag_analysis['window_first_tick']}..{diag_analysis['window_last_tick']}) "
              f"max_activity={ds.get('max_activity_span_ns')}ns max_adapter_step={ds.get('max_adapter_step_ns')}ns "
              f"max_world={ds.get('max_world_ns')}ns max_send={ds.get('max_send_ns')}ns max_snapshot={ds.get('max_snapshot_prep_ns')}ns "
              f"max_gap={ds.get('max_unobserved_gap_ns')}ns")
        for r in diag_analysis["slow_records_top"][:5]:
            ph = r.get("world_phases_ns") or {}
            top_phases = sorted(((k, v) for k, v in ph.items() if v), key=lambda x: x[1], reverse=True)[:3]
            print(f"    slow tick={r.get('tick')} activity={r.get('activity_span_ns')}ns adapter={r.get('adapter_step_ns')}ns "
                  f"world={r.get('world_ns')}ns send={r.get('send_ns')}ns(max {r.get('send_max_ns')} calls {r.get('send_calls')}) "
                  f"snapshot={r.get('snapshot_prep_ns')}ns gap={r.get('max_unobserved_gap_ns')}ns "
                  f"clients={r.get('clients')} entities={r.get('entities')} npcs={r.get('npcs')} "
                  f"gc={r.get('gc_cycles')} goroutines={r.get('goroutines')} top_phases={top_phases}")
    if failed:
        for c in failed:
            print(f"  FAIL {c['check']}: {c['detail']}")
        sys.exit(1)


if __name__ == "__main__":
    main()
