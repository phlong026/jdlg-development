package cn.iyque.phase1;

import static org.assertj.core.api.Assertions.assertThat;

import java.sql.DriverManager;
import org.flywaydb.core.Flyway;
import org.junit.jupiter.api.Test;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.datasource.SingleConnectionDataSource;

class SourceMigrationTest {
 @Test void migrationPreservesManualAndAmbiguousFieldsAndScrubsAlreadyWithdrawnCopies() throws Exception {
  String url="jdbc:h2:mem:sourceUpgrade;MODE=MySQL";
  try(var connection=DriverManager.getConnection(url,"sa","")){
   Flyway.configure().dataSource(url,"sa","").target("6").load().migrate();
   var db=new JdbcTemplate(new SingleConnectionDataSource(connection,true));
   db.update("""
    INSERT INTO crm_customer(id,addedTimeSource,phone,buildingArea,mergedInto)
    VALUES ('incoming','miniprogram','13800007001',NULL,'target'),
           ('target','miniprogram','13800007002',100,NULL),
           ('manual','manual','13800007003',NULL,NULL),
           ('unclear','miniprogram','13800007004',NULL,NULL)
    """);
   db.update("INSERT INTO crm_followup(customerId,operatorId,content,kind) VALUES ('target','admin','保存资料','profile')");
   db.update("""
    INSERT INTO crm_source(id,customerId,originCustomerId,kind,phone)
    VALUES ('s1','target','incoming','miniprogram',''),
           ('s2','target','target','miniprogram',''),
           ('s3','target','incoming','archive','13800007001'),
           ('s4','target','target','archive','13800007002'),
           ('s5','unclear','unclear','miniprogram','13800007004'),
           ('s6','unclear','unclear','miniprogram','')
    """);
   Flyway.configure().dataSource(url,"sa","").target("7").load().migrate();
   assertThat(db.queryForObject("SELECT contactSource FROM crm_customer WHERE id='incoming'",String.class)).isEqualTo("s1");
   assertThat(db.queryForObject("SELECT profileSource FROM crm_customer WHERE id='incoming'",String.class)).isEqualTo("s1");
   assertThat(db.queryForObject("SELECT COUNT(*) FROM crm_customer WHERE id<>'incoming' AND (contactSource IS NOT NULL OR profileSource IS NOT NULL)",Integer.class)).isZero();
   assertThat(db.queryForObject("SELECT phone FROM crm_customer WHERE id='incoming'",String.class)).isEmpty();
   assertThat(db.queryForObject("SELECT phone FROM crm_source WHERE id='s3'",String.class)).isEmpty();
   assertThat(db.queryForObject("SELECT phone FROM crm_source WHERE id='s4'",String.class)).isEqualTo("13800007002");
   assertThat(db.queryForList("SELECT phone FROM crm_customer WHERE id<>'incoming'",String.class))
     .containsExactlyInAnyOrder("13800007002","13800007003","13800007004");
  }
 }
}
