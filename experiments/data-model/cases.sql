SET search_path=ctx_next,pg_catalog;
SHOW server_version;
CREATE FUNCTION expect(ok boolean, label text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
 IF ok IS DISTINCT FROM true THEN RAISE EXCEPTION 'FAILED %',label; END IF;
 RAISE NOTICE 'OK %',label;
END $$;
CREATE FUNCTION rejected(statement text, expected text) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
 EXECUTE statement;
 RETURN false;
EXCEPTION WHEN OTHERS THEN
 IF position(expected IN SQLERRM)=0 THEN RAISE; END IF;
 RETURN true;
END $$;

\set t '00000000-0000-0000-0000-000000000022'
\set g '00000000-0000-0000-0000-000000000011'
INSERT INTO task VALUES (:'g',null,'group','Export','owner','proposal1');
INSERT INTO task VALUES (:'t',:'g','work','Contract and client','owner',null);
DO $$ BEGIN
 PERFORM expect(rejected($q$INSERT INTO task VALUES (gen_random_uuid(),null,'work','X','u','proposal1')$q$,'unique constraint'),'proposal deduplication');
 PERFORM expect(rejected($q$INSERT INTO task VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000022','work','X','u',null)$q$,'existing group'),'parent must be a group');
END $$;

INSERT INTO source_version(source_id,object_key,revision,digest)
VALUES ('arch','adr040','v2','h2'),('analytics','adr040','copy','h2'),('arch','adr040','v3','h3');
INSERT INTO architecture_link VALUES (1,'api','uses','core','allowed_import','manifest');
DO $$ BEGIN
 PERFORM expect((SELECT count(*)=2 FROM source_version WHERE digest='h2'),'equal bytes distinct origins');
END $$;
INSERT INTO criterion VALUES (:'t','R1',1,'old contract',1,'section 2'),
    (:'t','R2',1,'reader',null,null),(:'t','R1',2,'new contract',3,'section 2');
INSERT INTO plan VALUES (:'t',1,'plan1'),(:'t',2,'plan2');
INSERT INTO plan_part VALUES
    (:'t',1,'contract','{"api":"main","schemas":"dev"}','{lint}'),
    (:'t',1,'reader','{}','{}'),
    (:'t',2,'contract','{"api":"main","schemas":"dev"}','{lint}'),
    (:'t',2,'reader','{}','{}');
INSERT INTO part_criterion VALUES
    (:'t',1,'contract','R1',1),(:'t',1,'reader','R2',1),
    (:'t',2,'contract','R1',2),(:'t',2,'reader','R2',1);
CREATE FUNCTION submit(p int,k text,artifact text,commits jsonb DEFAULT '{}') RETURNS bigint LANGUAGE sql AS $$
 INSERT INTO review_request(task_id,plan_rev,part,reviewer,requested_by,artifact_ref,commits)
 VALUES ('00000000-0000-0000-0000-000000000022',p,k,'dev','agent',artifact,commits) RETURNING id
$$;
DO $$
DECLARE p bigint; a bigint; b bigint; x bigint; attempt bigint;
BEGIN
 p:=submit(1,null,'plan1');
 PERFORM expect(rejected($q$SELECT submit(1,'reader','r1')$q$,'plan not approved'),'plan first');
 PERFORM expect(rejected($q$INSERT INTO part_criterion SELECT id,1,'reader','R1',1 FROM task WHERE kind='work'$q$,'already presented'),'seal plan');
 PERFORM expect(rejected(format('INSERT INTO decision VALUES (%s,''stranger'',''approve'')',p),'not current or not assigned'),'authorized reviewer');
 INSERT INTO decision VALUES (p,'dev','approve');
 PERFORM expect(rejected($q$SELECT submit(1,'contract','a1','{"api":"a"}')$q$,'repository set mismatch'),'incomplete manifest');
 a:=submit(1,'contract','a1','{"api":"a","schemas":"s"}');
 x:=submit(1,'reader','b1');
 PERFORM expect((SELECT count(*)=2 FROM inbox),'two parallel reviews');
 b:=submit(1,'reader','b1');
 PERFORM expect(rejected(format('INSERT INTO decision VALUES (%s,''dev'',''approve'')',x),'not current or not assigned'),'stale answer with same content');
 INSERT INTO decision VALUES (a,'dev','approve');
 PERFORM expect((SELECT count(*)=1 AND min(id)=b FROM inbox),'unselected request stays open');
 INSERT INTO decision VALUES (b,'dev','approve');
 PERFORM expect(rejected(format('UPDATE decision SET verdict=''return'' WHERE request_id=%s',a),'append only'),'decision history');
 PERFORM expect((SELECT state='checks_due' FROM work_progress),'accepted but checks missing');
 INSERT INTO check_attempt(request_id,check_key) VALUES (a,'lint') RETURNING id INTO attempt;
 INSERT INTO check_attempt(request_id,check_key) VALUES (a,'lint') RETURNING id INTO x;
 INSERT INTO check_outcome VALUES (attempt,true,'run1');
 PERFORM expect((SELECT state='checks_due' FROM work_progress),'late check cannot replace newer attempt');
 INSERT INTO check_outcome VALUES (x,true,'run2');
 INSERT INTO git_proof VALUES (a,'api','main','a','head1','obs1'),
    (a,'schemas','main','s','head2','obs2'),(a,'schemas','dev','wrong','head3','obs3');
 PERFORM expect((SELECT state='merge_due' FROM work_progress) AND
    (SELECT repos_due=ARRAY['schemas'] FROM part_progress WHERE part='contract'),'missing second repo, wrong branch and SHA ignored');
 INSERT INTO git_proof VALUES (a,'schemas','dev','s','head4','obs4');
 PERFORM expect((SELECT state='evidence_complete' FROM work_progress),'both Git facts present');
 p:=submit(2,null,'plan2');
 PERFORM expect((SELECT state='plan_review' FROM work_progress),'new plan awaits approval');
 PERFORM expect((SELECT count(*)=2 AND bool_and(state='accepted' AND plan_rev=1) FROM current_part),
                'pending plan retains visible accepted baseline');
 PERFORM expect((SELECT count(*)=1 AND min(id)=p FROM inbox),'only new plan is actionable');
 INSERT INTO decision VALUES (p,'dev','approve');
 PERFORM expect((SELECT state='stale' FROM current_part WHERE part='contract') AND
                (SELECT state='accepted' FROM current_part WHERE part='reader'),'R1 invalidated, R2 retained');
 a:=submit(2,'contract','a2','{"api":"a2","schemas":"s"}');
 INSERT INTO decision VALUES (a,'dev','return');
 PERFORM expect((SELECT state='returned' FROM current_part WHERE part='contract'),'return never reactivates a1');
 a:=submit(2,'contract','a3','{"api":"a3","schemas":"s"}');
 INSERT INTO decision VALUES (a,'dev','approve');
 PERFORM expect((SELECT cardinality(checks_due)=1 AND cardinality(repos_due)=2 FROM part_progress
  WHERE part='contract'),'new submission needs new facts');
END $$;

CREATE ROLE reader_a;
CREATE ROLE reader_b;
GRANT USAGE ON SCHEMA ctx_next TO reader_a, reader_b;
GRANT SELECT ON visible_links TO reader_a, reader_b;
INSERT INTO message(account,thread_key,external_id) VALUES ('mail','thread1','event1');
DO $$ BEGIN PERFORM expect(rejected($q$INSERT INTO message(account,thread_key,external_id)
 VALUES ('mail','thread1','event1')$q$,'unique constraint'),'repeat delivery deduplicated'); END $$;
INSERT INTO message_task VALUES (1,:'t');
INSERT INTO message_reader VALUES (1,'reader_a');
INSERT INTO task_reader VALUES (:'t','reader_a'),(:'t','reader_b');
SET ROLE reader_a;
DO $$ BEGIN PERFORM expect((SELECT count(*)=1 FROM visible_links),'allowed private link'); END $$;
SET ROLE reader_b;
DO $$ BEGIN
 PERFORM expect((SELECT count(*)=0 FROM visible_links),'team member cannot see private link');
 PERFORM expect(NOT has_table_privilege('message_task','SELECT'),'no raw link access');
END $$;
RESET ROLE;
DELETE FROM message_reader WHERE reader='reader_a';
SET ROLE reader_a;
DO $$ BEGIN PERFORM expect((SELECT count(*)=0 FROM visible_links),'revocation removes link'); END $$;
RESET ROLE;
