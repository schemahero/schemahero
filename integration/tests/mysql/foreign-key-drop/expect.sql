alter table `org` modify column `project_id` int (11) not null;
alter table org drop constraint old_project_fk;
