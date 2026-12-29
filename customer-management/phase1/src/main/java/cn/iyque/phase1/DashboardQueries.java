package cn.iyque.phase1;

import cn.iyque.phase1.Models.Customer;
import java.time.*;
import java.util.*;
import javax.persistence.EntityManager;
import javax.persistence.Tuple;
import javax.persistence.criteria.*;
import org.springframework.data.jpa.domain.Specification;
import org.springframework.stereotype.Repository;

@Repository
class DashboardQueries {
 private static final ZoneId SHANGHAI=ZoneId.of("Asia/Shanghai");
 private final EntityManager em;
 DashboardQueries(EntityManager em){this.em=em;}

 record Day(Instant now,Instant start,Instant end) {
  static Day at(Instant now) {
   LocalDate date=now.atZone(SHANGHAI).toLocalDate();
   return new Day(now,date.atStartOfDay(SHANGHAI).toInstant(),date.plusDays(1).atStartOfDay(SHANGHAI).toInstant());
  }
 }

 // The list filter and each conditional aggregate share exactly the same queue predicate.
 // The public pool has its own visibility rules, applied before these predicates.
 static Predicate queue(Root<Customer> r,CriteriaBuilder b,String queue,Day day) {
  Predicate open=r.get("stage").in("new","following");
  return switch(queue) {
   case "added" -> b.and(b.notEqual(r.get("addedTimeSource"),"unknown"),
     b.greaterThanOrEqualTo(r.get("createdAt"),day.start()),b.lessThan(r.get("createdAt"),day.end()));
   case "today" -> b.and(open,b.greaterThanOrEqualTo(r.get("nextFollowupAt"),day.start()),b.lessThan(r.get("nextFollowupAt"),day.end()));
   case "overdue" -> b.and(open,b.lessThan(r.get("nextFollowupAt"),day.now()));
   case "unplanned" -> b.and(open,b.isNull(r.get("nextFollowupAt")));
   case "unassigned" -> b.and(b.isNull(r.get("ownerId")),b.isNull(r.get("ownerUsername")));
   case "pending" -> b.equal(r.get("lifecycle"),"pending");
   case "new" -> b.equal(r.get("stage"),"new");
   case "all","pool" -> b.conjunction();
   default -> throw new ApiException(400,"待办筛选无效");
  };
 }

 private static Expression<Long> matching(CriteriaBuilder b,Predicate condition) {
  return b.coalesce(b.sum(b.<Long>selectCase().when(condition,1L).otherwise(0L)),0L);
 }
 record Summary(Map<String,Long> overview,long todayAdded,long unknownAddedTime) {}
 Summary summary(Specification<Customer> visible,Day day,long pool) {
  CriteriaBuilder b=em.getCriteriaBuilder();
  CriteriaQuery<Tuple> q=b.createTupleQuery();
  Root<Customer> r=q.from(Customer.class);
  List<String> queues=List.of("new","today","overdue","unplanned","unassigned","pending");
  List<Selection<?>> fields=new ArrayList<>();
  fields.add(b.count(r).alias("all"));
  for(String key:queues)fields.add(matching(b,queue(r,b,key,day)).alias(key));
  fields.add(matching(b,b.equal(r.get("stage"),"won")).alias("won"));
  fields.add(matching(b,queue(r,b,"added",day)).alias("added"));
  fields.add(matching(b,b.equal(r.get("addedTimeSource"),"unknown")).alias("unknown"));
  q.multiselect(fields).where(visible.toPredicate(r,q,b));
  Tuple totals=em.createQuery(q).getSingleResult();
  Map<String,Long> overview=new LinkedHashMap<>();
  overview.put("all",totals.get("all",Long.class));
  for(String key:queues)overview.put(key,totals.get(key,Long.class));
  overview.put("pool",pool);
  overview.put("won",totals.get("won",Long.class));
  return new Summary(overview,totals.get("added",Long.class),totals.get("unknown",Long.class));
 }

 List<Customer> recent(Specification<Customer> visibleKnown) {
  CriteriaBuilder b=em.getCriteriaBuilder();
  CriteriaQuery<Customer> q=b.createQuery(Customer.class);
  Root<Customer> r=q.from(Customer.class);
  q.select(r).where(visibleKnown.toPredicate(r,q,b)).orderBy(b.desc(r.get("createdAt")),b.asc(r.get("id")));
  return em.createQuery(q).setMaxResults(5).getResultList();
 }
}
