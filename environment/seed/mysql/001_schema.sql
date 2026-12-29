-- Frozen legacy source schema (MySQL 5.7). Synthetic data only.
CREATE TABLE patients_legacy (
  patient_id VARCHAR(32) NOT NULL PRIMARY KEY,
  name       VARCHAR(120) NOT NULL,
  dob        DATE NOT NULL,
  sex        VARCHAR(8) NOT NULL,
  mrn        VARCHAR(32) NOT NULL,
  revision   INT NOT NULL DEFAULT 1
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE encounters_legacy (
  enc_id     VARCHAR(32) NOT NULL PRIMARY KEY,
  patient_id VARCHAR(32) NOT NULL,
  arrival_ts DATETIME NOT NULL,
  zone       VARCHAR(32) NOT NULL,
  acuity     INT NOT NULL,
  note       VARCHAR(400) NOT NULL,
  revision   INT NOT NULL DEFAULT 1,
  KEY idx_arrival (arrival_ts)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
