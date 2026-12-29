package cn.iyque.phase1;

import static cn.iyque.phase1.Models.*;
import static org.assertj.core.api.Assertions.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import static org.mockito.Mockito.*;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.time.*;
import java.util.*;
import javax.servlet.http.Cookie;
import org.hibernate.resource.jdbc.spi.StatementInspector;
import org.junit.jupiter.api.*;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.autoconfigure.web.servlet.MockMvcPrint;
import org.springframework.boot.test.mock.mockito.MockBean;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.util.ReflectionTestUtils;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.TransactionDefinition;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;
import org.springframework.test.web.servlet.MockMvc;

@SpringBootTest(properties={
 "spring.datasource.url=jdbc:h2:mem:dashboard;MODE=MySQL;DB_CLOSE_DELAY=-1",
 "spring.datasource.username=sa","spring.datasource.password=","spring.datasource.driver-class-name=org.h2.Driver",
 "spring.jpa.properties.hibernate.session_factory.statement_inspector=cn.iyque.phase1.DashboardQueryTest$SqlCount",
 "crm.admin-password=TestDashboard!2026","crm.secure-cookie=false","crm.demo=false","crm.jobs.enabled=false",
 "crm.wecom.corp-id=dashboard-test","crm.standalone-enabled=true","logging.level.root=WARN"
})
@AutoConfigureMockMvc(print=MockMvcPrint.NONE)
class DashboardQueryTest {
 @DynamicPropertySource static void fixture(DynamicPropertyRegistry registry) {
  String port=System.getenv("DASHBOARD_MYSQL_PORT");
  if(port==null)return;
  int localPort=Integer.parseInt(port);
  if(localPort<1024||localPort>65535)throw new IllegalArgumentException("invalid fixture port");
  registry.add("spring.datasource.url",()->"jdbc:mysql://127.0.0.1:"+localPort+"/dashboard_test?useUnicode=true&characterEncoding=UTF-8&serverTimezone=Asia/Shanghai");
  registry.add("spring.datasource.username",()->"fixture");
  registry.add("spring.datasource.password",()->Objects.requireNonNull(System.getenv("DASHBOARD_MYSQL_PASSWORD")));
  registry.add("spring.datasource.driver-class-name",()->"com.mysql.cj.jdbc.Driver");
 }
 public static class SqlCount implements StatementInspector {
  private static final ThreadLocal<Integer> total=new ThreadLocal<>();
  private static final ThreadLocal<Runnable> onCustomerRead=new ThreadLocal<>();
  public String inspect(String sql) {
   if(onCustomerRead.get()!=null&&sql.contains(" from crm_customer "))onCustomerRead.get().run();
   if(total.get()!=null)total.set(total.get()+1);
   return sql;
  }
 }
 @Autowired MockMvc mvc;
 @Autowired CustomerService service;
 @Autowired JdbcTemplate jdbc;
 @Autowired PlatformTransactionManager transactions;
 @MockBean Clock clock;
 @Autowired ObjectMapper json;
 @Autowired Repositories.Customers customers;
 @Autowired Repositories.Employees employees;
 @Autowired Repositories.Accounts accounts;
 @Autowired Repositories.Sessions sessions;
 // Shanghai 2026-12-27, including the exact local midnight and the last MySQL microsecond.
 private static final Instant START=Instant.parse("2026-12-26T16:00:00Z");
 private static final Instant END=START.plusSeconds(86400), NOW=START.plusSeconds(43200);
 private Cookie admin,staff;
 private Cookie session(String username){
  String token=UUID.randomUUID().toString();
  Session s=new Session();s.setId(AuthService.hash(token));s.setUsername(username);s.setExpiresAt(Instant.now().plusSeconds(3600));sessions.save(s);
  return new Cookie("CRM_SESSION",token);
 }
 private Employee employee(String id,String name,boolean active){
  Employee e=new Employee();e.setId(id);e.setName(name);e.setActive(active);return e;
 }
 private Account account(String username,String name,boolean enabled){
  Account a=new Account();a.setUsername(username);a.setDisplayName(name);a.setEnabled(enabled);return a;
 }
 @BeforeEach void setup(){
  when(clock.instant()).thenReturn(NOW);
  clear();
  employees.save(employee("worker","顾问",true));
  Account a=account("desk","负责人",true);a.setEmployeeId("worker");accounts.save(a);
  admin=session("admin");staff=session("desk");
 }
 @AfterEach void clear(){
  ReflectionTestUtils.setField(service,"aggregateDashboard",true);
  customers.deleteAllInBatch();sessions.deleteAllInBatch();employees.deleteAllInBatch();
  accounts.deleteAllInBatch(accounts.findAll().stream().filter(a->!"admin".equals(a.getUsername())).toList());
 }
 private Customer row(String id,String username,String owner,String stage,Instant created,Instant due){
  Customer c=new Customer();c.setId(id);c.setName("客户"+id);c.setOwnerUsername(username);c.setOwnerId(owner);
  c.setStage(stage);c.setAddedTimeSource("manual");c.setCreatedAt(created);c.setUpdatedAt(START);c.setNextFollowupAt(due);return c;
 }
 private void generate(int owners){
  customers.deleteAllInBatch();
  List<Account> users=new ArrayList<>();
  List<Employee> workers=new ArrayList<>();
  List<Customer> rows=new ArrayList<>();
  for(int i=0;i<owners;i++){
   String key=i==0?"desk":"owner"+i;
   if(i>0&&i%3==0)users.add(account(key,"账号"+i,i%2==0));
   if(i%3==1)workers.add(employee(key,"员工"+i,i%2==0));
   for(int j=0;j<8;j++){
    Customer c=row("c"+i+"-"+j,i%3==0?key:null,i%3==0?null:key,
      List.of("new","following","won","paused").get(j%4),START.plusSeconds(j*600L),
      j==5?null:START.plusSeconds(j*600L-1));
    if(j==7)c.setAddedTimeSource("unknown");
    rows.add(c);
   }
  }
  accounts.saveAll(users);employees.saveAll(workers);customers.saveAll(rows);
 }
 private record Reading(JsonNode body,int sql,long nanos){}
 private Reading read(Cookie cookie,String endpoint)throws Exception{
  SqlCount.total.set(0);
  try{
   long start=System.nanoTime();
   byte[] body=mvc.perform(get("/api/"+endpoint).cookie(cookie)).andExpect(status().isOk()).andReturn().getResponse().getContentAsByteArray();
   long elapsed=System.nanoTime()-start;
   return new Reading(json.readTree(body),SqlCount.total.get(),elapsed);
  }finally{SqlCount.total.remove();}
 }
 private Reading variant(Cookie cookie,String path,boolean aggregate)throws Exception{
  ReflectionTestUtils.setField(service,"aggregateDashboard",aggregate);
  return read(cookie,path);
 }
 private Reading compare(Cookie actor,String path,boolean newFirst,int pair,int owners)throws Exception{
  Reading first=variant(actor,path,newFirst);
  Reading second=variant(actor,path,!newFirst);
  Reading old=newFirst?second:first, current=newFirst?first:second;
  assertThat(current.body()).isEqualTo(old.body());
  if(path.equals("dashboard")){
   assertThat(current.sql()).isEqualTo(6); // includes 2 auth lookups for admin or 3 for employee
   assertThat(Instant.parse(current.body().get("asOf").asText())).isEqualTo(NOW);
   if(pair>=0){
    String role=actor==admin?"admin":"staff";
    System.out.printf("DASHBOARD,%d,%s,%d,legacy,%d,%d%n",owners,role,pair,old.sql(),old.nanos());
    System.out.printf("DASHBOARD,%d,%s,%d,aggregate,%d,%d%n",owners,role,pair,current.sql(),current.nanos());
   }
  }else{
   assertThat(current.sql()).isEqualTo(actor==admin?4:5);
  }
  return current;
 }
 @Test void constantQueryCountAndFullPayload()throws Exception{
  int pairs=Integer.getInteger("dashboard.pairs",1);
  assertThat(pairs).isPositive();
  for(int owners:List.of(0,1,16,128)){
   generate(owners);
   for(Cookie actor:List.of(admin,staff)){
    Reading overview=compare(actor,"overview",false,-1,owners);
    for(int i=-2;i<pairs;i++){
     Reading current=compare(actor,"dashboard",i%2==0,i,owners);
     assertThat(current.body().get("team").size()).isEqualTo(actor==admin?owners:0);
     assertThat(current.body().get("overview")).isEqualTo(overview.body());
     int visible=actor==admin?owners:Math.min(1,owners);
     assertThat(overview.body().get("all").asLong()).isEqualTo(visible*8);
     assertThat(current.body().get("unknownAddedTime").asLong()).isEqualTo(visible);
     assertThat(current.body().get("todayAdded").asLong()).isEqualTo(visible*7);
     assertThat(current.body().get("recent").size()).isEqualTo(visible==0?0:5);
    }
   }
  }
 }
 @Test void ownershipAndShanghaiBoundariesMatchQueuesIncludingMergedAndPublicPool()throws Exception{
  employees.save(employee("former","原员工",false));
  accounts.save(account("disabled","停用的账号",false));
  Customer a=row("a","desk","other","new",START,START);
  a.setProtectionExpiresAt(NOW.plusNanos(1000));
  Customer b=row("b",null,"worker","following",END.minusNanos(1000),NOW);
  Customer c=row("c","desk",null,"new",END.plusSeconds(1),null);
  c.setAddedTimeSource("unknown");c.setLifecycle("pending");
  Customer d=row("d","disabled","worker","following",END,END);
  Customer e=row("e",null,"former","won",START.minusNanos(1000),START);
  Customer f=row("f",null,"missing","paused",START,null);
  Customer g=row("g",null,null,"new",START,NOW.minusNanos(1000));
  Customer h=row("h","desk",null,"new",NOW,NOW);h.setMergedInto("a");
  Customer i=row("i","desk",null,"new",NOW,NOW);i.setProtectionExpiresAt(NOW);
  Customer j=row("j","disabled",null,"new",NOW,NOW);j.setProtectionExpiresAt(NOW.minusNanos(1000));
  Customer k=row("k","desk",null,"new",NOW,NOW);k.setPoolAt(START);k.setProtectionExpiresAt(END);
  customers.saveAll(List.of(a,b,c,d,e,f,g,h,i,j,k));
  for(Cookie actor:List.of(admin,staff)){
   boolean manager=actor==admin;
   JsonNode dash=compare(actor,"dashboard",true,-1,0).body();
   JsonNode counts=compare(actor,"overview",true,-1,0).body();
   assertThat(counts).isEqualTo(dash.get("overview"));
   assertThat(counts).isEqualTo(json.valueToTree(Map.of("all",manager?7:3,"new",manager?3:2,"today",manager?3:2,
     "overdue",manager?2:1,"unplanned",1,"unassigned",manager?1:0,"pending",1,"pool",3,"won",manager?1:0)));
   assertThat(dash.get("todayAdded").asInt()).isEqualTo(manager?4:2);
   assertThat(dash.get("unknownAddedTime").asInt()).isOne();
   assertThat(dash.get("recent")).extracting(node->node.get("id").asText()).containsExactlyElementsOf(
     manager?List.of("d","b","a","f","g"):List.of("b","a"));
   for(String queue:List.of("all","new","today","overdue","unplanned","unassigned","pending","pool","added","won")){
    String key=queue.equals("won")?"stage":"queue";
    JsonNode page=read(actor,"customers?"+key+"="+queue).body();
    assertThat(page.get("totalElements").asLong()).as(queue).isEqualTo(
      (queue.equals("added")?dash.get("todayAdded"):counts.get(queue)).asLong());
   }
   if(!manager){assertThat(dash.get("team")).isEmpty();continue;}
   assertThat(dash.get("team")).isEqualTo(json.readTree(json.writeValueAsBytes(List.of(
     new CustomerService.TeamRow("desk","负责人",2,1,1,1),
     new CustomerService.TeamRow("disabled","停用的账号",1,0,0,0),
     new CustomerService.TeamRow("former","原员工",1,0,0,0),
     new CustomerService.TeamRow("missing","missing（已停用）",1,0,0,0),
     new CustomerService.TeamRow("worker","顾问",1,1,0,0)))));
  }
 }
 @Test void accountLabelWinsThenEmployeeThenDisabledAndUnauthenticatedReadersStayOut()throws Exception{
  employees.saveAll(List.of(employee("desk","不应覆盖账号",true),employee("empty","员工回退",false)));
  accounts.saveAll(List.of(account("empty",null,false),account("disabled",null,false)));
  customers.saveAll(List.of(row("a","desk",null,"new",START,null),row("b","empty",null,"new",START,null),
    row("c","disabled",null,"new",START,null)));
  assertThat(compare(admin,"dashboard",false,-1,0).body().get("team")).extracting(node->node.get("name").asText())
    .containsExactly("负责人","disabled（已停用）","员工回退");
  for(String endpoint:List.of("overview","dashboard")){
   mvc.perform(get("/api/"+endpoint)).andExpect(status().isUnauthorized());
   mvc.perform(get("/api/"+endpoint).cookie(session("disabled"))).andExpect(status().isUnauthorized());
   employees.save(employee("worker","停用顾问",false));
   mvc.perform(get("/api/"+endpoint).cookie(staff)).andExpect(status().isForbidden());
  }
 }
 @Test void unboundStaffCannotInheritAnEmployeeWhoseIdMatchesTheOldSentinel()throws Exception{
  Account unbound=accounts.save(account("unbound","未绑定",true));
  employees.save(employee("__unbound__","真实员工",true));
  Cookie user=session(unbound.getUsername());
  Customer own=row("mine","unbound","worker","new",START,null);
  Customer other=row("theirs",null,"__unbound__","new",NOW,null);
  Customer pool=row("public",null,"__unbound__","new",NOW,null);pool.setPoolAt(START);
  customers.saveAll(List.of(own,other,pool));
  assertThat(CustomerWorkflow.owns(unbound,other)).isFalse();
  for(boolean aggregate:List.of(true,false)){
   JsonNode dash=variant(user,"dashboard",aggregate).body();
   assertThat(dash.at("/overview/all").asInt()).isOne();
   assertThat(dash.at("/overview/pool").asInt()).isOne();
   assertThat(dash.get("recent")).extracting(node->node.get("id").asText()).containsExactly("mine");
   assertThat(read(user,"overview").body()).isEqualTo(dash.get("overview"));
  }
  assertThat(read(user,"customers").body().get("content")).extracting(node->node.get("id").asText()).containsExactly("mine");
  assertThat(service.export(unbound,null)).extracting(Customer::getId).containsExactly("mine");
  mvc.perform(get("/api/customers/theirs").cookie(user)).andExpect(status().isForbidden());
  Account linked=account("linked","正常绑定",true);linked.setEmployeeId("__unbound__");accounts.save(linked);
  assertThat(read(session("linked"),"dashboard").body().get("recent")).extracting(node->node.get("id").asText()).containsExactly("theirs");
 }
 @Test void aSingleInstantDrivesTheWholeRequestEvenAcrossMidnight()throws Exception{
  Customer c=row("midnight","desk",null,"new",START,START);c.setProtectionExpiresAt(END);
  customers.save(c);
  for(String endpoint:List.of("overview","dashboard")){
   reset(clock);
   when(clock.instant()).thenReturn(START,END);
   JsonNode body=variant(admin,endpoint,true).body();
   verify(clock,times(1)).instant();
   JsonNode counts=endpoint.equals("dashboard")?body.get("overview"):body;
   assertThat(counts.get("today").asInt()).isOne();
   assertThat(counts.get("overdue").asInt()).isZero();
   assertThat(counts.get("pool").asInt()).isZero();
   if(endpoint.equals("dashboard")){
    assertThat(Instant.parse(body.get("asOf").asText())).isEqualTo(START);
    assertThat(body.get("todayAdded").asInt()).isOne();
    assertThat(body.at("/team/0/today").asInt()).isOne();
   }
  }
 }
 @Test void committedUpdateBetweenQueriesOnlyAppearsOnTheNextDashboard()throws Exception{
  customers.save(row("before","desk",null,"new",START,START));
  TransactionTemplate independent=new TransactionTemplate(transactions);
  independent.setPropagationBehavior(TransactionDefinition.PROPAGATION_REQUIRES_NEW);
  int[] reads={0};
  SqlCount.onCustomerRead.set(()->{
   if(++reads[0]==2)independent.executeWithoutResult(s->
     assertThat(jdbc.update("update crm_customer set stage='won',version=version+1 where id='before'")).isOne());
  });
  JsonNode first;
  try{first=variant(admin,"dashboard",true).body();}
  finally{SqlCount.onCustomerRead.remove();}
  assertThat(reads[0]).isEqualTo(4);
  assertThat(first.at("/recent/0/stage").asText()).isEqualTo("new");
  assertThat(first.at("/team/0/today").asInt()).isOne();
  assertThat(first.at("/overview/won").asInt()).isZero();
  JsonNode next=read(admin,"dashboard").body();
  assertThat(next.at("/recent/0/stage").asText()).isEqualTo("won");
  assertThat(next.at("/team/0/today").asInt()).isZero();
  assertThat(next.at("/overview/won").asInt()).isOne();
 }
}
