#!/usr/bin/env ruby
# scripts/export_legacy.rb - frozen synthetic legacy export (not executed).
# Defect G12: selects by a timestamp window instead of a stable key cursor, so a retry can lose
# rows at the boundary or duplicate rows; nothing reconciles per key before cutover.
require "time"
cutoff = ARGV[0] || Time.utc(2025, 12, 1).strftime("%Y-%m-%d %H:%M:%S")
rows = `mysql -N -e "SELECT enc_id, patient_id, arrival_ts, zone, acuity, note, revision FROM legacy_resus.encounters_legacy WHERE arrival_ts >= '${cutoff}'"`
puts rows
