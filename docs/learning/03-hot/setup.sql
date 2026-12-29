CREATE EXTENSION pageinspect;
CREATE EXTENSION pgstattuple;
CREATE EXTENSION dblink;
CREATE TABLE users(id bigint PRIMARY KEY);
CREATE TABLE videos(id bigint PRIMARY KEY);
INSERT INTO users SELECT generate_series(1,5000);
INSERT INTO videos VALUES(1);
