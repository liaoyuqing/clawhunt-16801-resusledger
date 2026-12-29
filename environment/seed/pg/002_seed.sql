-- Synthetic seed for ResusLedger. Every name, MRN and date below is fictional.
INSERT INTO patients(patient_id, name, dob, sex, mrn, blood_type) VALUES
 ('pat-001', 'Synthetic Patient Alpha', '1970-01-15', 'F', 'SYN-0001', 'O+'),
 ('pat-002', 'Synthetic Patient Bravo', '1982-06-02', 'M', 'SYN-0002', 'A+'),
 ('pat-003', 'Synthetic Patient Charlie', '1994-11-23', 'F', 'SYN-0003', 'B+'),
 ('pat-004', 'Synthetic Patient Delta', '1957-03-08', 'M', 'SYN-0004', 'O-'),
 ('pat-005', 'Synthetic Patient Echo', '2004-09-19', 'F', 'SYN-0005', 'AB+'),
 ('pat-006', 'Synthetic Patient Foxtrot', '2012-02-29', 'M', 'SYN-0006', 'A-');

INSERT INTO encounters(encounter_id, patient_id, arrival_ts, current_zone, status) VALUES
 ('enc-001', 'pat-001', '2026-01-04T08:00:00Z', 'ED', 'open'),
 ('enc-002', 'pat-002', '2026-01-04T08:05:00Z', 'ED', 'open'),
 ('enc-003', 'pat-003', '2026-01-04T08:10:00Z', 'ED', 'open'),
 ('enc-004', 'pat-004', '2026-01-04T08:15:00Z', 'ED', 'open'),
 ('enc-005', 'pat-005', '2026-01-04T08:20:00Z', 'ED', 'open'),
 ('enc-006', 'pat-006', '2026-01-04T08:25:00Z', 'ED', 'open');
