#!/usr/bin/env python3
"""M7-02/M7-03 §C: merge standalone bot report + Zone /metrics samples,
per-second world time series, nav-failure classification and tick-diag ring."""
import argparse
import json
import os
import re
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

    configured_npcs = None
    mc = re.search(r"npcs=(\d+)", args.npc_config or "")
    if mc:
        configured_npcs = int(mc.group(1))

    cpu_s = d("process_cpu_seconds")

    # World time series (1 s sampling during the window).
    series = bot.get("world_series") or []
    npc_series = {}
    if series:
        live = [int(s.get("live_npcs", 0)) for s in series]
        engaged = [int(s.get("npcs_engaged", 0)) for s in series]
        has_split = any(("registered_npcs" in s or "npc_corpses" in s) for s in series)
        registered = [int(s.get("registered_npcs", 0)) for s in series]
        corpses = [int(s.get("npc_corpses", 0)) for s in series]
        alive_samples = sum(1 for v in live if v > 0)
        eng_samples = sum(1 for v in engaged if v > 0)
        all_alive_samples = None
        all_alive_fraction = None
        if configured_npcs is not None:
            all_alive_samples = sum(1 for v in live if v == configured_npcs)
            all_alive_fraction = round(all_alive_samples / len(live), 3)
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
            "all_alive_samples": all_alive_samples,
            "all_alive_fraction": all_alive_fraction,
            "configured_npcs": configured_npcs,
            "has_split_fields": has_split,
            "registered_min": min(registered) if has_split else None,
            "registered_max": max(registered) if has_split else None,
            "registered_avg": round(sum(registered) / len(registered), 2) if has_split else None,
            "corpses_min": min(corpses) if has_split else None,
            "corpses_max": max(corpses) if has_split else None,
            "corpses_avg": round(sum(corpses) / len(corpses), 2) if has_split else None,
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

    # M7-04 bounded slow navigation-search trace (with NPC/target/cache
    # context), correlated by tick with the tick diagnostics slow ring below.
    nav_slow_raw = load_json(os.path.join(sc, "nav-slow.json")) or {}
    slow_nav_all = nav_slow_raw.get("records") or []
    if w_first and w_last:
        slow_nav = [r for r in slow_nav_all if w_first - 2 <= int(r.get("tick", 0)) <= w_last + 2]
    else:
        slow_nav = slow_nav_all
    slow_nav_reasons = Counter(str(r.get("reason", "unknown")) for r in slow_nav)
    by_npc = {}
    for r in slow_nav:
        key = f"{r.get('npc_net_id', 0)}:{r.get('npc_name', '')}"
        e = by_npc.setdefault(key, {"count": 0, "max_us": 0, "reasons": Counter()})
        e["count"] += 1
        e["max_us"] = max(e["max_us"], int(r.get("elapsed_us", 0)))
        e["reasons"][str(r.get("reason", "unknown"))] += 1
    nav_slow_analysis = {
        "threshold_ms": nav_slow_raw.get("threshold_ms"),
        "count_total": nav_slow_raw.get("count", len(slow_nav_all)),
        "count_in_window": len(slow_nav),
        "slow_searches_process": nav_slow_raw.get("slow_searches"),
        "max_us_process": nav_slow_raw.get("max_us"),
        "reasons_in_window": dict(slow_nav_reasons),
        "by_npc": {k: {"count": v["count"], "max_us": v["max_us"], "reasons": dict(v["reasons"])} for k, v in by_npc.items()},
        "records_in_window": sorted(slow_nav, key=lambda r: int(r.get("elapsed_ns", 0)), reverse=True)[:16],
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
        wire = dict(diag.get("wire") or {})
        wire["window_delta"] = False
        diag_start_path = bot.get("diag_start_file") or os.path.join(sc, "zone-tick-diag-start.json")
        diag_start = load_json(diag_start_path)
        if diag_start and diag_start.get("wire"):
            sw, ew = diag_start["wire"], diag.get("wire") or {}
            scalar_keys = [
                "event_first_sends", "event_retransmit_sends", "event_first_bytes", "event_retransmit_bytes",
                "ack_arrivals",
            ]
            map_keys = [
                "send_calls_by_type", "send_bytes_by_type", "drained_by_kind",
                "event_first_by_kind", "event_retransmit_by_kind", "incoming_by_type",
            ]
            delta = {}
            for k in scalar_keys:
                delta[k] = int(ew.get(k, 0)) - int(sw.get(k, 0))
            for k in map_keys:
                em, sm = ew.get(k) or {}, sw.get(k) or {}
                keys = set(em) | set(sm)
                delta[k] = {key: int(em.get(key, 0)) - int(sm.get(key, 0)) for key in sorted(keys)}
            delta["window_delta"] = True
            for k in ("max_send_calls_per_tick", "max_send_bytes_per_tick", "max_event_recipients",
                      "max_event_first_per_tick", "max_event_retransmit_per_tick", "max_events_drained_per_tick"):
                delta[k] = ew.get(k, 0)
            wire = delta
        diag_analysis = {
            "summary": diag.get("summary") or {},
            "wire": wire,
            "slow_records_total": len(slow),
            "slow_records_in_window": len(in_window),
            "window_first_tick": first_tick,
            "window_last_tick": last_tick,
            "slow_records_top": in_window[:8],
            "phase_order": diag.get("phase_order") or [],
        }
        diag_by_tick = {int(r.get("tick", 0)): r for r in slow}
        correlated = []
        for r in nav_slow_analysis["records_in_window"]:
            tick = int(r.get("tick", 0))
            drec = diag_by_tick.get(tick)
            item = dict(r)
            item["tick_diag_slow"] = drec is not None
            if drec is not None:
                item["tick_diag"] = {
                    "activity_span_ns": drec.get("activity_span_ns"),
                    "adapter_step_ns": drec.get("adapter_step_ns"),
                    "world_ns": drec.get("world_ns"),
                    "world_phases_ns": drec.get("world_phases_ns"),
                    "max_unobserved_gap_ns": drec.get("max_unobserved_gap_ns"),
                    "gc_cycles": drec.get("gc_cycles"),
                    "gc_pause_total_ns": drec.get("gc_pause_total_ns"),
                    "goroutines": drec.get("goroutines"),
                    "clients": drec.get("clients"),
                    "entities": drec.get("entities"),
                    "npcs": drec.get("npcs"),
                }
            correlated.append(item)
        nav_slow_analysis["records_in_window"] = correlated
        nav_slow_analysis["tick_diag_matched_in_window"] = sum(1 for r in correlated if r.get("tick_diag_slow"))

    # M7-04 per-tick NPC distribution (cumulative counters/gauges from
    # World.publishLiveStats, delta over the measured window). Old reports
    # without these keys cleanly fall back to sampled values with present=false.
    hist = {}
    for i in range(16):
        hist[str(i)] = d(f"game_npc_alive_ticks_{i}")
    hist["16+"] = d("game_npc_alive_ticks_16plus")
    hist_total = sum(hist.values())
    ticks_metric = d("game_npc_ticks_total")
    alive_any_ticks = sum(v for k, v in hist.items() if k != "0")
    engaged_ticks = d("game_npc_combat_ticks")
    per_tick_total = hist_total if hist_total > 0 else ticks_metric
    all_cfg_ticks = None
    all_cfg_frac = None
    if configured_npcs is not None and configured_npcs < 16 and per_tick_total > 0:
        all_cfg_ticks = hist.get(str(configured_npcs), 0)
        all_cfg_frac = round(all_cfg_ticks / per_tick_total, 4)
    corpse_ticks = d("game_npc_corpse_ticks")
    npc_ticks = {
        "present": bool(hist_total > 0 or ticks_metric > 0),
        "total": per_tick_total,
        "ticks_metric": ticks_metric,
        "histogram": hist,
        "alive_any_ticks": alive_any_ticks,
        "alive_any_fraction": round(alive_any_ticks / per_tick_total, 4) if per_tick_total > 0 else 0.0,
        "configured_npcs": configured_npcs,
        "all_configured_alive_ticks": all_cfg_ticks,
        "all_configured_alive_fraction": all_cfg_frac,
        "corpse_ticks": corpse_ticks,
        "corpse_fraction": round(corpse_ticks / per_tick_total, 4) if per_tick_total > 0 else 0.0,
        "engaged_ticks": engaged_ticks,
        "engaged_fraction": round(engaged_ticks / per_tick_total, 4) if per_tick_total > 0 else 0.0,
    }

    out = {
        "label": args.label,
        "clients": args.clients,
        "fire_mode": bot.get("fire_mode") or "random",
        "window_s": win,
        "warmup_s": bot.get("warmup_s"),
        "protocol_mode": bot.get("protocol_mode") or "v3",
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
            "events_produced": d("tickfire_zone_events_produced"),
            "events_enqueued": d("tickfire_zone_events_enqueued"),
            "events_first_sent": d("tickfire_zone_events_first_sent"),
            "events_retransmit_sent": d("tickfire_zone_events_retransmit_sent"),
            "event_single_datagrams": d("tickfire_zone_event_single_datagrams"),
            "event_batch_datagrams": d("tickfire_zone_event_batch_datagrams"),
            "event_batch_events": d("tickfire_zone_event_batch_events"),
            "event_first_bytes": d("tickfire_zone_event_first_bytes"),
            "event_retransmit_bytes": d("tickfire_zone_event_retransmit_bytes"),
            "event_batch_bytes": d("tickfire_zone_event_batch_bytes"),
            "event_oversize_single": d("tickfire_zone_event_oversize_single"),
            "event_batch_encode_errors": d("tickfire_zone_event_batch_encode_errors"),
            "events_queue_rejected": d("tickfire_zone_events_queue_rejected"),
            "kick_overflow": d("tickfire_zone_kick_overflow"),
            "event_ack_datagrams": d("tickfire_zone_event_ack_datagrams"),
            "event_ack_batch_datagrams": d("tickfire_zone_event_ack_batch_datagrams"),
            "event_ack_items": d("tickfire_zone_event_ack_items"),
            "event_ack_unknown": d("tickfire_zone_event_ack_unknown"),
            "event_ack_batches_throttled": d("tickfire_zone_event_ack_batches_throttled"),
            "event_ack_wait_count": d("tickfire_zone_event_ack_wait_count"),
            "event_ack_wait_sum_ns": d("tickfire_zone_event_ack_wait_sum_ns"),
            "event_ack_wait_max_ns": pct("tickfire_zone_event_ack_wait_max_ns"),
            "event_ack_proc_count": d("tickfire_zone_event_ack_proc_count"),
            "event_ack_proc_sum_ns": d("tickfire_zone_event_ack_proc_sum_ns"),
            "event_ack_proc_max_ns": pct("tickfire_zone_event_ack_proc_max_ns"),
            "control_wait_count": d("tickfire_zone_control_wait_count"),
            "control_wait_sum_ns": d("tickfire_zone_control_wait_sum_ns"),
            "control_wait_max_ns": pct("tickfire_zone_control_wait_max_ns"),
            "control_drops_kind_auth": d("tickfire_zone_control_drops_kind_auth"),
            "control_drops_kind_ready": d("tickfire_zone_control_drops_kind_ready"),
            "control_drops_kind_leave": d("tickfire_zone_control_drops_kind_leave"),
            "control_drops_kind_event_ack": d("tickfire_zone_control_drops_kind_event_ack"),
            "control_drops_kind_other": d("tickfire_zone_control_drops_kind_other"),
            "control_drops_kind_event_ack_batch": d("tickfire_zone_control_drops_kind_event_ack_batch"),
            "control_queue_high_water": pct("tickfire_zone_control_queue_high_water"),
            "critical_queue_high_water": pct("tickfire_zone_critical_queue_high_water"),
            "pending_events": pct("tickfire_zone_pending_events"),
            "pending_events_high_water": pct("tickfire_zone_pending_events_high_water"),
            "pending_events_max_per_session": pct("tickfire_zone_pending_events_max_per_session"),
            "event_batch_size_1": d("tickfire_zone_event_batch_size_1"),
            "event_batch_size_2_4": d("tickfire_zone_event_batch_size_2_4"),
            "event_batch_size_5_8": d("tickfire_zone_event_batch_size_5_8"),
            "event_batch_size_9_16": d("tickfire_zone_event_batch_size_9_16"),
            "event_batch_size_17_32": d("tickfire_zone_event_batch_size_17_32"),
            "event_batch_size_33_64": d("tickfire_zone_event_batch_size_33_64"),
            "event_ack_delivery_count": d("tickfire_zone_event_ack_delivery_count"),
            "event_ack_delivery_sum_ticks": d("tickfire_zone_event_ack_delivery_sum_ticks"),
            "event_ack_delivery_max_ticks": pct("tickfire_zone_event_ack_delivery_max_ticks"),
            "send_calls": d("tickfire_zone_send_calls"),
            "send_bytes": d("tickfire_zone_send_bytes"),
            "send_ns": d("tickfire_zone_send_ns"),
            "send_max_ns": pct("tickfire_zone_send_max_ns"),
            "send_max_calls_per_tick": pct("tickfire_zone_send_max_calls_per_tick"),
            "send_max_ns_per_tick": pct("tickfire_zone_send_max_ns_per_tick"),
            "inputs_accepted": d("tickfire_zone_inputs_accepted"),
            "inputs_rejected": d("tickfire_zone_inputs_rejected"),
            "input_mailbox_overwrites": d("tickfire_zone_input_mailbox_overwrites"),
            "control_drops": d("tickfire_zone_control_drops"),
            "control_drops_critical": d("tickfire_zone_control_drops_critical"),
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
            "npc_combat_ticks": engaged_ticks,
            "npc_corpse_ticks": corpse_ticks,
            "npc_alive_any_ticks": d("game_npc_alive_any_ticks"),
            "npc_ticks_total": ticks_metric,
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
            "nav_slow_searches": d("game_nav_slow_searches"),
            "nav_fail_start_snap": d("game_nav_fail_start_snap"),
            "nav_fail_goal_snap": d("game_nav_fail_goal_snap"),
            "nav_fail_budget": d("game_nav_fail_budget"),
            "nav_fail_unreachable": d("game_nav_fail_unreachable"),
            "nav_fail_path_too_long": d("game_nav_fail_path_too_long"),
            "nav_fail_backoffs": d("game_nav_fail_backoffs"),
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
            "npc_registered": pct("game_npc_registered"),
            "npc_corpses": pct("game_npc_corpses"),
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
        "npc_ticks": npc_ticks,
        "nav_analysis": nav_analysis,
        "nav_slow_analysis": nav_slow_analysis,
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
    chk("control_drops_critical_zero", out["zone_window"]["control_drops_critical"] == 0,
        str(out["zone_window"]["control_drops_critical"]))
    if bw.get("events_received") is not None and bw.get("acks_sent") is not None:
        ack_items = bw.get("ack_items_sent")
        if ack_items is None or (ack_items == 0 and bw.get("acks_sent", 0) > 0):
            ack_items = bw.get("acks_sent")
        chk("loadbot_acks_every_event", ack_items == bw.get("events_received"),
            f"ack_items={ack_items} ack_datagrams={bw.get('acks_sent')} ack_batch_dgrams={bw.get('ack_batch_datagrams', 0)} "
            f"received={bw.get('events_received')} duplicate_events={bw.get('events_duplicate')}")
    if "tickfire_zone_events_first_sent" in me or "tickfire_zone_events_first_sent" in ms:
        zw0 = out["zone_window"]
        chk("events_sent_equals_first_plus_retransmit",
            zw0["events_sent"] == zw0["events_first_sent"] + zw0["events_retransmit_sent"],
            f"sent={zw0['events_sent']} first={zw0['events_first_sent']} retransmit={zw0['events_retransmit_sent']}")
        chk("event_batch_encode_errors_zero", zw0["event_batch_encode_errors"] == 0,
            str(zw0["event_batch_encode_errors"]))
        if (out.get("protocol_mode") or "").startswith("v4"):
            chk("v4_event_batch_sent", zw0["event_batch_datagrams"] > 0 or zw0["events_first_sent"] == 0,
                f"batch_dgrams={zw0['event_batch_datagrams']} batch_events={zw0['event_batch_events']} first={zw0['events_first_sent']}")
            if out.get("protocol_mode") == "v4-batch-ack":
                chk("v4_ack_batch_used", zw0["event_ack_batch_datagrams"] > 0 or zw0["event_ack_items"] == 0,
                    f"ack_batch_dgrams={zw0['event_ack_batch_datagrams']} acks={zw0['event_ack_datagrams']} items={zw0['event_ack_items']}")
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
            if npc_ticks["present"]:
                # Per-tick cumulative counters are authoritative: separate
                # "at least one alive", "all configured alive", "corpses" and
                # "actually in combat".
                chk("npc_alive_any_all_ticks",
                    npc_ticks["total"] > 0 and npc_ticks["alive_any_ticks"] == npc_ticks["total"],
                    f"alive_any={npc_ticks['alive_any_ticks']}/{npc_ticks['total']} "
                    f"alive_any_frac={npc_ticks['alive_any_fraction']} "
                    f"all_configured={npc_ticks['all_configured_alive_ticks']}/{npc_ticks['total']} "
                    f"all_configured_frac={npc_ticks['all_configured_alive_fraction']} "
                    f"sample_min={npc_series['live_npcs_min']} sample_all_alive_frac={npc_series['all_alive_fraction']}")
                chk("npc_engaged_tick_fraction_ge_50pct", npc_ticks["engaged_fraction"] >= 0.5,
                    f"engaged_ticks={npc_ticks['engaged_ticks']}/{npc_ticks['total']} "
                    f"engaged_frac={npc_ticks['engaged_fraction']} "
                    f"corpse_ticks={npc_ticks['corpse_ticks']} "
                    f"sample_engaged_frac={npc_series['engaged_fraction']}")
            else:
                # Legacy raw summaries (pre-M7-04) only have 1 s samples.
                chk("npc_alive_all_samples", npc_series["live_npcs_min"] > 0,
                    f"legacy-sampled min={npc_series['live_npcs_min']} avg={npc_series['live_npcs_avg']} max={npc_series['live_npcs_max']} alive_frac={npc_series['alive_fraction']}")
                chk("npc_engaged_fraction_ge_50pct", npc_series["engaged_fraction"] >= 0.5,
                    f"legacy-sampled engaged_frac={npc_series['engaged_fraction']} avg={npc_series['engaged_avg']}")

    failed = [c for c in checks if not c["ok"]]
    out["checks"] = checks
    out["verdict"] = "PASS" if not failed else "FAIL"
    with open(os.path.join(sc, "summary.json"), "w", encoding="utf-8") as fh:
        json.dump(out, fh, indent=2, sort_keys=True)
    zw = out["zone_window"]
    print(f"[{args.label}] verdict={out['verdict']} clients={args.clients} window={win:.1f}s fire_mode={out['fire_mode']}"
          + (f" config=({args.npc_config})" if args.npc_config else ""))
    print(f"  snapshots: bot {bw.get('snapshot_hz_per_client', 0):.2f} Hz/client, zone sent={zw['snapshots_sent']}, "
          f"events sent={zw['events_sent']} acked={zw['events_acked']} dropped={zw['events_dropped']} "
          f"control_drops={zw['control_drops']} critical={zw['control_drops_critical']} "
          f"bot_events={bw.get('events_received')} bot_acks={bw.get('acks_sent')} bot_dup={bw.get('events_duplicate')}")
    print(f"  protocol: mode={out.get('protocol_mode')} events_produced={zw['events_produced']} enqueued={zw['events_enqueued']} "
          f"first={zw['events_first_sent']} retrans={zw['events_retransmit_sent']} sent={zw['events_sent']} acked={zw['events_acked']} dropped={zw['events_dropped']} "
          f"single_dgrams={zw['event_single_datagrams']} batch_dgrams={zw['event_batch_datagrams']} batch_events={zw['event_batch_events']} "
          f"first_bytes={zw['event_first_bytes']} retrans_bytes={zw['event_retransmit_bytes']} batch_bytes={zw['event_batch_bytes']} "
          f"oversize_single={zw['event_oversize_single']} batch_encode_errors={zw['event_batch_encode_errors']} "
          f"queue_rejected={zw['events_queue_rejected']} kick_overflow={zw['kick_overflow']} "
          f"ack_single_dgrams={zw['event_ack_datagrams']} ack_batch_dgrams={zw['event_ack_batch_datagrams']} ack_items={zw['event_ack_items']} "
          f"ack_unknown={zw['event_ack_unknown']} ack_throttled={zw['event_ack_batches_throttled']} "
          f"ack_wait_max_ns={zw['event_ack_wait_max_ns']} ack_proc_max_ns={zw['event_ack_proc_max_ns']} "
          f"pending={zw['pending_events']} pending_high={zw['pending_events_high_water']} pending_max_session={zw['pending_events_max_per_session']} "
          f"control_high={zw['control_queue_high_water']} critical_high={zw['critical_queue_high_water']} "
          f"drops_kind={{ack:{zw['control_drops_kind_event_ack']}, ack_batch:{zw['control_drops_kind_event_ack_batch']}, other:{zw['control_drops_kind_other']}}} "
          f"batch_sizes=[{zw['event_batch_size_1']},{zw['event_batch_size_2_4']},{zw['event_batch_size_5_8']},{zw['event_batch_size_9_16']},{zw['event_batch_size_17_32']},{zw['event_batch_size_33_64']}] "
          f"ack_delivery_count={zw['event_ack_delivery_count']} avg_ticks={round(zw['event_ack_delivery_sum_ticks']/zw['event_ack_delivery_count'],2) if zw['event_ack_delivery_count'] else 0} max_ticks={zw['event_ack_delivery_max_ticks']} "
          f"send_calls={zw['send_calls']} send_bytes={zw['send_bytes']} send_max_ns={zw['send_max_ns']} send_max_calls_per_tick={zw['send_max_calls_per_tick']} send_max_ns_per_tick={zw['send_max_ns_per_tick']}")
    print(f"  tick window: ticks={zw['ticks']} game_tick(samples={zw['game_tick_samples']} zero={zw['game_tick_zero_samples']}) "
          f"p50={zw['game_tick_p50_us']:.1f} p95={zw['game_tick_p95_us']:.1f} p99={zw['game_tick_p99_us']:.1f} max={zw['game_tick_max_us']:.1f} us; "
          f"tickfire p50={zw['tickfire_p50_us']} p95={zw['tickfire_p95_us']} p99={zw['tickfire_p99_us']} max={zw['tickfire_max_us']} us zero={zw['tickfire_zero_samples']} over_budget={zw['over_budget']}")
    print(f"  actions: attacks={zw['attacks_started']} hits={zw['hits_resolved']} deaths={zw['deaths']} respawns={zw['respawns']} "
          f"(npc d/r={zw['npc_deaths']}/{zw['npc_respawns']} player d/r={zw['player_deaths']}/{zw['player_respawns']} "
          f"reinforcements={zw['npc_reinforcements']} target_lost={zw['npc_target_lost']} npc_combat_ticks={zw['npc_combat_ticks']}) "
          f"projectiles fired={zw['projectiles_fired']} impact={zw['projectiles_impact']} expired={zw['projectiles_expired']} peak={zw['projectiles_peak']} "
          f"status_applied={zw['status_applied']}")
    if npc_ticks["present"]:
        key = "16+" if configured_npcs is not None and configured_npcs >= 16 else str(configured_npcs)
        print(f"  npc ticks: total={npc_ticks['total']} alive_any={npc_ticks['alive_any_ticks']}/{npc_ticks['total']} "
              f"({npc_ticks['alive_any_fraction']:.4f}) configured={configured_npcs} "
              f"all_configured_alive={npc_ticks['all_configured_alive_ticks']}/{npc_ticks['total']} "
              f"({npc_ticks['all_configured_alive_fraction']}) corpse_ticks={npc_ticks['corpse_ticks']} "
              f"({npc_ticks['corpse_fraction']:.4f}) engaged_ticks={npc_ticks['engaged_ticks']}/{npc_ticks['total']} "
              f"({npc_ticks['engaged_fraction']:.4f}) hist={npc_ticks['histogram']}")
    if npc_series:
        split = ""
        if npc_series.get("has_split_fields"):
            split = (f" registered min/avg/max={npc_series['registered_min']}/{npc_series['registered_avg']}/{npc_series['registered_max']}"
                     f" corpses min/avg/max={npc_series['corpses_min']}/{npc_series['corpses_avg']}/{npc_series['corpses_max']}"
                     f" all_alive_frac={npc_series['all_alive_fraction']}")
        print(f"  npc series: samples={npc_series['samples']} covered={npc_series['covered_s']}s live_npcs min/avg/max="
              f"{npc_series['live_npcs_min']}/{npc_series['live_npcs_avg']}/{npc_series['live_npcs_max']} alive_frac={npc_series['alive_fraction']} "
              f"engaged min/avg/max={npc_series['engaged_min']}/{npc_series['engaged_avg']}/{npc_series['engaged_max']} engaged_frac={npc_series['engaged_fraction']} "
              f"npc_deaths={npc_series['npc_deaths']} npc_respawns={npc_series['npc_respawns']} player_deaths={npc_series['player_deaths']} "
              f"nav_failures={npc_series['nav_failures']}{split}")
    print(f"  process: cpu={out['zone_process_window']['cpu_percent_of_one_core']:.2f}% of 1 core, goroutines={g0}->{g1}, "
          f"heap_alloc={out['zone_end_gauges']['heap_alloc_bytes']} heap_sys={out['zone_end_gauges']['heap_sys_bytes']} "
          f"gc={out['zone_process_window']['gc_count']} pause_ms={out['zone_process_window']['gc_pause_total_ns']/1e6:.2f}")
    print(f"  gauges: entities={out['zone_end_gauges']['live_entities']} npcs={out['zone_end_gauges']['live_npcs']} "
          f"registered={out['zone_end_gauges']['npc_registered']} corpses={out['zone_end_gauges']['npc_corpses']} "
          f"engaged={out['zone_end_gauges']['live_npcs_engaged']} projectiles={out['zone_end_gauges']['live_projectiles']} "
          f"statuses={out['zone_end_gauges']['live_status_effects']} fortress pending={zw['fortress_pending']} peak={zw['fortress_peak_pending']}")
    print(f"  network: bytes_in={zw['transport_bytes_in']} bytes_out={zw['transport_bytes_out']} "
          f"packets_in={zw['transport_packets_in']} packets_out={zw['transport_packets_out']} "
          f"bot_bytes_in={bw.get('bytes_in')} bot_packets_in={bw.get('packets_in')}")
    print(f"  navigation: searches={zw['nav_searches']} replans={zw['nav_replans']} failures={zw['nav_failures']} stalls={zw['nav_stalls']} "
          f"fail[start={zw['nav_fail_start_snap']} goal={zw['nav_fail_goal_snap']} budget={zw['nav_fail_budget']} "
          f"unreachable={zw['nav_fail_unreachable']} path_too_long={zw['nav_fail_path_too_long']}] backoffs={zw['nav_fail_backoffs']} "
          f"target_lost={zw['npc_target_lost']} recorded_in_window={len(nav_records)} reasons={dict(nav_reason_counts)}")
    if nav_slow_analysis["count_total"] or nav_slow_analysis["count_in_window"]:
        nsa = nav_slow_analysis
        print(f"  nav slow: threshold_ms={nsa['threshold_ms']} total={nsa['count_total']} in_window={nsa['count_in_window']} "
              f"max_us={nsa['max_us_process']} reasons={nsa['reasons_in_window']} by_npc={nsa['by_npc']} "
              f"tick_diag_matched={nsa.get('tick_diag_matched_in_window', 0)}")
        for r in nsa["records_in_window"][:5]:
            td = r.get("tick_diag") or {}
            tp = td.get("world_phases_ns") or {}
            top_phases = sorted(((k, v) for k, v in tp.items() if v), key=lambda x: x[1], reverse=True)[:3]
            print(f"    slow search tick={r.get('tick')} elapsed={r.get('elapsed_us')}us npc=#{r.get('npc_net_id')}:{r.get('npc_name')} "
                  f"npc_state={r.get('npc_state')} target=#{r.get('target_net_id')}:{r.get('target_name')} "
                  f"target_state={r.get('target_state')} dead={r.get('target_dead')} grounded={r.get('target_grounded')} y={r.get('target_y')} "
                  f"from={r.get('from')} to={r.get('to')} reached={r.get('reached')} reason={r.get('reason')} "
                  f"expansions={r.get('expansions')} raw_path={r.get('raw_path_len')} path={r.get('path_len')} "
                  f"cache[tiles_before={r.get('tiles_before')} cached={r.get('tiles_cached')} builds={r.get('tile_builds')} "
                  f"evict={r.get('tile_evictions')} cells={r.get('cell_builds')} edges={r.get('edge_checks')}] "
                  f"gate[owner={r.get('gate_owner')} broken={r.get('gate_broken')} blocked={r.get('gate_blocked')}] "
                  f"tick_diag={r.get('tick_diag_slow')} activity={td.get('activity_span_ns')} world={td.get('world_ns')} "
                  f"gap={td.get('max_unobserved_gap_ns')} gc={td.get('gc_cycles')} top_phases={top_phases}")
    if diag_analysis:
        ds = diag_analysis["summary"]
        print(f"  tick diag: threshold={ds.get('slow_threshold_ms')}ms total_ticks={ds.get('total_ticks')} slow={ds.get('slow_count')} "
              f"(in window {diag_analysis['slow_records_in_window']}, ticks {diag_analysis['window_first_tick']}..{diag_analysis['window_last_tick']}) "
              f"max_activity={ds.get('max_activity_span_ns')}ns max_adapter_step={ds.get('max_adapter_step_ns')}ns "
              f"max_world={ds.get('max_world_ns')}ns max_send={ds.get('max_send_ns')}ns max_snapshot={ds.get('max_snapshot_prep_ns')}ns "
              f"max_gap={ds.get('max_unobserved_gap_ns')}ns")
        wr = diag_analysis.get("wire") or {}
        if wr:
            print(f"  wire: window_delta={wr.get('window_delta')} first_sends={wr.get('event_first_sends')} "
                  f"retransmit_sends={wr.get('event_retransmit_sends')} first_bytes={wr.get('event_first_bytes')} "
                  f"retransmit_bytes={wr.get('event_retransmit_bytes')} acks_in={wr.get('ack_arrivals')} "
                  f"send_calls_by_type={wr.get('send_calls_by_type')} send_bytes_by_type={wr.get('send_bytes_by_type')} "
                  f"first_by_kind={wr.get('event_first_by_kind')} retransmit_by_kind={wr.get('event_retransmit_by_kind')} "
                  f"drained_by_kind={wr.get('drained_by_kind')} incoming_by_type={wr.get('incoming_by_type')} "
                  f"max_recipients={wr.get('max_event_recipients')} max_send_calls_tick={wr.get('max_send_calls_per_tick')} "
                  f"max_first_tick={wr.get('max_event_first_per_tick')} max_retransmit_tick={wr.get('max_event_retransmit_per_tick')}")
        for r in diag_analysis["slow_records_top"][:5]:
            ph = r.get("world_phases_ns") or {}
            top_phases = sorted(((k, v) for k, v in ph.items() if v), key=lambda x: x[1], reverse=True)[:3]
            print(f"    slow tick={r.get('tick')} activity={r.get('activity_span_ns')}ns adapter={r.get('adapter_step_ns')}ns "
                  f"world={r.get('world_ns')}ns send={r.get('send_ns')}ns(max {r.get('send_max_ns')} calls {r.get('send_calls')}) "
                  f"snapshot={r.get('snapshot_prep_ns')}ns gap={r.get('max_unobserved_gap_ns')}ns "
                  f"clients={r.get('clients')} entities={r.get('entities')} npcs={r.get('npcs')} "
                  f"gc={r.get('gc_cycles')} goroutines={r.get('goroutines')} "
                  f"event_first={r.get('event_first_sends')} event_retx={r.get('event_retransmit_sends')} "
                  f"event_recipients={r.get('event_recipients')} ack_in={r.get('ack_arrivals')} top_phases={top_phases}")
    if failed:
        for c in failed:
            print(f"  FAIL {c['check']}: {c['detail']}")
        sys.exit(1)


if __name__ == "__main__":
    main()
