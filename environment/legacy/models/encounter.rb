# models/encounter.rb - frozen synthetic legacy snapshot.
module ResusLedgerLegacy
  # A legacy encounter was one mutable row. Transfer overwrote zone directly (G9) and both
  # signatures were optional.
  class Encounter
    attr_accessor :encounter_id, :patient_id, :arrival_ts, :zone, :status

    def initialize(row)
      @encounter_id = row["enc_id"]
      @patient_id = row["patient_id"]
      @arrival_ts = Time.parse(row["arrival_ts"].to_s)
      @zone = row["zone"]
      @status = "open"
    end

    def transfer!(to_zone, _from_user, _to_user)
      # Defect G9: no dual signature, no lock, no history row.
      @zone = to_zone
    end
  end
end
