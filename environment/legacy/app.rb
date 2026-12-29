# app.rb - frozen synthetic Ruby legacy snapshot (not started by the environment).
# The real legacy service was a Rails monolith; this compact controller keeps the old behaviour
# visible for the migration contract.
require "json"
require "time"

module ResusLedgerLegacy
  # Synthetic fixture only: every id here is invented.
  class Application
    def initialize(db)
      @db = db
    end

    # G1/G2: triage and clock edits overwrite the single existing row, in local time, with no version.
    def update_triage(encounter_id, params)
      @db.exec_params(
        "UPDATE triage_notes SET acuity=$1, vitals=$2, note=$3, updated_at=$4 WHERE encounter_id=$5",
        [params[:acuity], params[:vitals].to_json, params[:note], Time.now.strftime("%Y-%m-%d %H:%M:%S"), encounter_id]
      )
    end

    # G3: every call inserts; no dedupe key, no 30 minute window.
    def green_channel(encounter_id, _params)
      @db.exec_params("INSERT INTO green_activations(encounter_id, activated_at) VALUES ($1, $2)", [encounter_id, Time.now.to_s])
    end

    # G4/G5: one mutable row; same user can review and co-sign; dose is a float.
    def review_order(order_id, user_id, dose)
      @db.exec_params("UPDATE medication_orders SET reviewed_by=$1, dose=$2 WHERE id=$3", [user_id, dose.to_f, order_id])
    end

    # G10: returns the whole patient row for any purpose.
    def patient(patient_id, _purpose)
      @db.exec_params("SELECT * FROM patients WHERE patient_id=$1", [patient_id]).first
    end

    # G12: ad-hoc export by timestamp range, no cursor, no reconciliation.
    def export_since(ts)
      @db.exec_params("SELECT * FROM encounters_legacy WHERE arrival_ts >= $1", [ts])
    end
  end
end
