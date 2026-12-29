-- Synthetic legacy corpus for ResusLedger.
INSERT INTO patients_legacy(patient_id, name, dob, sex, mrn, revision) VALUES
 ('lg-pat-01', 'Synthetic Legacy Patient 01', '1968-04-11', 'F', 'LMRN-0001', 1),
 ('lg-pat-02', 'Synthetic Legacy Patient 02', '1974-07-19', 'M', 'LMRN-0002', 1),
 ('lg-pat-03', 'Synthetic Legacy Patient 03', '1981-01-05', 'F', 'LMRN-0003', 1),
 ('lg-pat-04', 'Synthetic Legacy Patient 04', '1990-10-30', 'M', 'LMRN-0004', 1),
 ('lg-pat-05', 'Synthetic Legacy Patient 05', '1955-12-01', 'F', 'LMRN-0005', 1),
 ('lg-pat-06', 'Synthetic Legacy Patient 06', '2001-03-17', 'M', 'LMRN-0006', 1),
 ('lg-pat-07', 'Synthetic Legacy Patient 07', '1987-08-08', 'F', 'LMRN-0007', 1),
 ('lg-pat-08', 'Synthetic Legacy Patient 08', '2011-06-21', 'M', 'LMRN-0008', 1);

INSERT INTO encounters_legacy(enc_id, patient_id, arrival_ts, zone, acuity, note, revision) VALUES
 ('lg-enc-001', 'lg-pat-01', '2025-12-01 07:10:00', 'ED', 2, 'Synthetic legacy note 01', 1),
 ('lg-enc-002', 'lg-pat-02', '2025-12-01 07:20:00', 'ED', 3, 'Synthetic legacy note 02', 1),
 ('lg-enc-003', 'lg-pat-03', '2025-12-01 07:30:00', 'ED', 2, 'Synthetic legacy note 03', 1),
 ('lg-enc-004', 'lg-pat-04', '2025-12-01 07:40:00', 'ED', 4, 'Synthetic legacy note 04', 1),
 ('lg-enc-005', 'lg-pat-05', '2025-12-01 07:50:00', 'ED', 1, 'Synthetic legacy note 05', 1),
 ('lg-enc-006', 'lg-pat-06', '2025-12-01 08:00:00', 'ED', 3, 'Synthetic legacy note 06', 1),
 ('lg-enc-007', 'lg-pat-07', '2025-12-01 08:10:00', 'ED', 2, 'Synthetic legacy note 07', 1),
 ('lg-enc-008', 'lg-pat-08', '2025-12-01 08:20:00', 'ED', 4, 'Synthetic legacy note 08', 1),
 ('lg-enc-009', 'lg-pat-01', '2025-12-02 09:00:00', 'OBS', 3, 'Synthetic legacy note 09', 1),
 ('lg-enc-010', 'lg-pat-03', '2025-12-02 09:10:00', 'OBS', 2, 'Synthetic legacy note 10', 1),
 ('lg-enc-011', 'lg-pat-05', '2025-12-02 09:20:00', 'ED', 5, 'Synthetic legacy note 11', 1),
 ('lg-enc-012', 'lg-pat-07', '2025-12-02 09:30:00', 'ED', 3, 'Synthetic legacy note 12', 1);
