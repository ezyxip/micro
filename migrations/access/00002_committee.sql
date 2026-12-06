-- +goose Up
CREATE TABLE app.access_tournament (
    id text PRIMARY KEY CHECK (id <> '')
);
CREATE TABLE app.committee_member (
    tournament_id text REFERENCES app.access_tournament(id) ON DELETE CASCADE,
    user_id text CHECK (user_id <> ''),
    PRIMARY KEY (tournament_id, user_id)
);
CREATE TABLE app.committee_role (
    tournament_id text,
    user_id text,
    role text CHECK (role IN ('tournament_admin', 'intake_operator', 'judge', 'check_corrector',
                              'scan_reader', 'appeal_commission_member', 'organizer', 'registrar')),
    PRIMARY KEY (tournament_id, user_id, role),
    FOREIGN KEY (tournament_id, user_id) REFERENCES app.committee_member ON DELETE CASCADE
);
CREATE TABLE app.team_leader (
    tournament_id text REFERENCES app.access_tournament(id) ON DELETE CASCADE,
    participation_id text CHECK (participation_id <> ''),
    user_id text NOT NULL CHECK (user_id <> ''),
    PRIMARY KEY (tournament_id, participation_id)
);

-- +goose Down
DROP TABLE app.team_leader, app.committee_role, app.committee_member, app.access_tournament;
