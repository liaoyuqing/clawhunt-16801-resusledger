# db/schema.rb - frozen synthetic legacy schema (MySQL 5.7).
ActiveRecord::Schema.define(version: 2025_12_01_000000) do
  create_table "patients", primary_key: "patient_id", id: :string, limit: 32 do |t|
    t.string "name", limit: 120, null: false
    t.date "dob", null: false
    t.string "sex", limit: 8, null: false
    t.string "mrn", limit: 32, null: false
    t.integer "revision", default: 1, null: false
  end

  create_table "encounters_legacy", primary_key: "enc_id", id: :string, limit: 32 do |t|
    t.string "patient_id", limit: 32, null: false
    t.datetime "arrival_ts", null: false
    t.string "zone", limit: 32, null: false
    t.integer "acuity", null: false
    t.string "note", limit: 400, null: false
    t.integer "revision", default: 1, null: false
  end

  # The legacy app also had single-row triage_notes and medication_orders tables that were
  # overwritten in place (defects G1, G2, G4). Only the two tables above are exported to the
  # migration fixture because the others have no trustworthy history.
end
