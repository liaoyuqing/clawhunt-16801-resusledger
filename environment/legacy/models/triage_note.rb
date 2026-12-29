# models/triage_note.rb - frozen synthetic legacy snapshot.
module ResusLedgerLegacy
  # Defect G1/G2: one row per encounter, updated in place. Empty strings and missing values were
  # both written as NULL, so the new platform must distinguish them.
  class TriageNote
    FIELDS = %w[acuity chief_complaint hr sbp dbp rr spo2 temp_c weight_kg].freeze

    def self.update!(db, encounter_id, params)
      values = FIELDS.map { |f| params[f].nil? || params[f].to_s.empty? ? nil : params[f] }
      db.exec_params("UPDATE triage_notes SET #{FIELDS.map { |f| f + '=$' + (FIELDS.index(f) + 1).to_s }.join(', ')} WHERE encounter_id=$10", values + [encounter_id])
    end
  end
end
