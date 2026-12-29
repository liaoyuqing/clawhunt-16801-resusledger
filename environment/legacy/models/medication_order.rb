# models/medication_order.rb - frozen synthetic legacy snapshot.
module ResusLedgerLegacy
  # Defect G4/G5/G6: the order is a single row and every transition mutates it. There is no state
  # machine, no same-actor guard, no integer microgram bound, no allergy check, no idempotency key.
  class MedicationOrder
    attr_accessor :id, :encounter_id, :drug, :dose, :status

    def initialize(row)
      @id = row["id"]
      @encounter_id = row["encounter_id"]
      @drug = row["drug"]
      @dose = row["dose"].to_f
      @status = row["status"]
    end

    def review!(user)
      @status = "reviewed"
      @reviewed_by = user
    end

    def cosign!(user)
      @status = "cosigned"
      @cosigned_by = user
    end

    def administer!(user, dose)
      # Defect G6: no row lock, no key, a retry inserts a second administration.
      @status = "administered"
      @administered_by = user
      @dose = dose.to_f
    end
  end
end
